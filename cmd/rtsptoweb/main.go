// Command rtsptoweb relays camera feeds to browsers.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/urfave/cli/v2"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "rtsptoweb:", err)
		os.Exit(1)
	}
}

var version = "dev"

func run(ctx context.Context, args []string, stderr io.Writer) error {
	return runCLI(ctx, args, os.Stdout, stderr, serve)
}

type startFunc func(context.Context, *config.Config, string) error

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer, start startFunc) error {
	app := &cli.App{
		Name: "rtsptoweb", Version: version,
		Usage:     "Serve camera streams over WebRTC, MSE, HLS and LL-HLS",
		UsageText: "rtsptoweb [options]",
		Writer:    stdout, ErrWriter: stderr, HideHelpCommand: true,
		Flags: []cli.Flag{
			&cli.PathFlag{Name: "config", Aliases: []string{"c"}, Value: "config.json", Usage: "Read and save configuration at FILE", TakesFile: true},
			&cli.StringFlag{Name: "init-config-env", Usage: "Initialize a missing config file from JSON in environment variable NAME"},
			&cli.BoolFlag{Name: "check", Usage: "Validate the configuration and exit without starting listeners or cameras"},
			&cli.BoolFlag{Name: "debug", Usage: "Ignored for compatibility. Set server.log_level in the configuration"},
		},
		Action: func(c *cli.Context) error {
			if c.NArg() != 0 {
				return fmt.Errorf("unexpected arguments: use -debug=false for a boolean flag")
			}
			path := c.Path("config")
			if path == "" {
				return fmt.Errorf("config path must not be empty")
			}
			cfg, warnings, err := loadOrInitialize(path, c.String("init-config-env"), c.Bool("check"))
			if err != nil {
				return err
			}
			if c.IsSet("debug") {
				fmt.Fprintln(stderr, "warning: -debug is ignored, use server.log_level")
			}
			for _, w := range warnings {
				fmt.Fprintln(stderr, "warning:", w)
			}
			if c.Bool("check") {
				fmt.Fprintf(stdout, "Configuration valid (%d streams)\n", len(cfg.Streams))
				return nil
			}
			level, _ := config.ParseLogLevel(cfg.Server.LogLevel)
			slog.SetDefault(slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level})))
			return start(c.Context, cfg, path)
		},
	}
	return app.RunContext(ctx, append([]string{app.Name}, args...))
}

func serve(ctx context.Context, cfg *config.Config, path string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// RTMP push (stage 9): the pushers of a channel run with it.
	pusher := push.NewManager(push.Options{Logf: func(format string, args ...any) { slog.Info(fmt.Sprintf(format, args...)) }})
	reg := streams.New(ctx, streams.Options{Defaults: cfg.ChannelDefaults, Output: pusher.Run})
	for id, s := range cfg.Streams {
		if err := reg.AddStream(id, s); err != nil {
			cancel()
			reg.Wait()
			return err
		}
	}

	// The single WebRTC port (webrtc_port), as in RTSPtoWebRTC run.
	var webrtcOpts server.WebRTCOptions
	if port := int(cfg.Server.WebRTCPort); port != 0 {
		u, t, err := server.ListenICE(port)
		if err != nil {
			cancel()
			reg.Wait()
			return err
		}
		defer u.Close()
		defer t.Close()
		webrtcOpts.ICEUDPMux, webrtcOpts.ICETCPMux = u, t
		slog.Info("WebRTC on one port, UDP and TCP", "port", port)
	}

	srv := server.New(reg, server.Options{Config: cfg, ConfigPath: path, WebRTC: webrtcOpts, Push: pusher})
	httpSrv := &http.Server{Addr: cfg.Server.HTTPPort, Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: idleTimeout}
	httpsSrv, acme, err := newHTTPSServer(cfg.Server, srv)
	if err != nil {
		cancel()
		srv.Close()
		reg.Wait()
		return err
	}
	servers := []*http.Server{httpSrv}
	if acme != nil {
		if s := acmeHTTP(acme, httpSrv, httpsRedirect(cfg.Server.HTTPSAutoTLSName, httpsSrv.Addr)); s != nil {
			servers = append(servers, s)
		}
	}

	errc := make(chan error, 2)
	pending := 1
	go func() { errc <- httpSrv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Server.HTTPPort, "streams", len(cfg.Streams))
	if httpsSrv != nil {
		pending++
		go func() { errc <- httpsSrv.ListenAndServeTLS("", "") }()
		slog.Info("listening https", "addr", httpsSrv.Addr, "auto_tls", cfg.Server.HTTPSAutoTLS)
		servers = append(servers, httpsSrv)
	}

	select {
	case err = <-errc:
		pending--
		// One listener failed; the others are shut down below.
	case <-ctx.Done():
		slog.Info("shutting down")
	}
	shutdownCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if serr := shutdown(shutdownCtx, cancel, servers, srv, reg); err == nil {
		err = serr
	}
	// Shutdown can run after ListenAndServe checks its shutdown flag
	// but before Serve registers the listener. Wait for that socket to
	// close as well, within the original shutdown deadline.
	for range pending {
		select {
		case <-errc:
		case <-shutdownCtx.Done():
			if err == nil {
				return shutdownCtx.Err()
			}
			return err
		}
	}
	return err
}

// shutdown stops the channels and the HTTP servers, then waits for the
// channels and their RTMP pushes to close, for the recordings of save/mp4
// to write their MP4 index and for the HLS sessions to end. The channels
// stopping ends the recordings and the pushes; ctx bounds the whole
// shutdown.
func shutdown(ctx context.Context, cancel context.CancelFunc, servers []*http.Server, srv *server.Server, reg *streams.Registry) error {
	cancel()
	var err error
	for _, s := range servers {
		if serr := s.Shutdown(ctx); err == nil {
			err = serr
		}
	}
	saved := make(chan struct{})
	go func() {
		reg.Wait()
		srv.Close()
		srv.Wait()
		close(saved)
	}()
	select {
	case <-saved:
	case <-ctx.Done():
		slog.Warn("shutdown: channels, RTMP pushes, recordings or HLS sessions still running, MP4 files may be incomplete")
	}
	return err
}

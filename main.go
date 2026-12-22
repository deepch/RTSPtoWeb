// RTSPtoWeb restreams cameras to the browser over WebRTC, MSE and HLS.
//
// main and run follow RTSPtoWebRTC main.go (github.com/deepch/RTSPtoWebRTC
// 46e6452): flags, signals, run(ctx, args, stderr) and graceful shutdown.
// The streams registry is built like the relay hub in RTSPtoWebRTC run, and
// internal/server is its handler as there, with the ICE port of webrtc_port
// opened here as in RTSPtoWebRTC run; the other players and the UI are
// wired in by the next stages. https.go adds the HTTPS listener of master next to
// the HTTP one, and the port 80 listener of https_auto_tls; all are shut
// down together.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	cfg, path, err := loadConfig(args, stderr)
	if err != nil {
		return err
	}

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
	go func() { errc <- httpSrv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Server.HTTPPort, "streams", len(cfg.Streams))
	if httpsSrv != nil {
		go func() { errc <- httpsSrv.ListenAndServeTLS("", "") }()
		slog.Info("listening https", "addr", httpsSrv.Addr, "auto_tls", cfg.Server.HTTPSAutoTLS)
		servers = append(servers, httpsSrv)
	}

	select {
	case err = <-errc:
		// One listener failed; the others are shut down below.
	case <-ctx.Done():
		slog.Info("shutting down")
	}
	shutdownCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if serr := shutdown(shutdownCtx, cancel, servers, srv, reg); err == nil {
		err = serr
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

// loadConfig reads the file named by -config, sets up logging at its
// log_level and logs the config warnings. It returns the path, where the
// config is saved back to (issue #398).
func loadConfig(args []string, stderr io.Writer) (*config.Config, string, error) {
	fl := flag.NewFlagSet("rtsptoweb", flag.ContinueOnError)
	fl.SetOutput(stderr)
	path := fl.String("config", "config.json", "path to the config file; changes made in the UI or API are saved to it")
	// -debug of master did nothing; it is still accepted so old command
	// lines start, and only warns.
	fl.Bool("debug", false, "ignored, kept for old command lines; use log_level in the config")
	if err := fl.Parse(args); err != nil {
		return nil, "", err
	}
	if fl.NArg() > 0 {
		// "-debug false" would stop parsing at "false" and skip the rest.
		return nil, "", fmt.Errorf("unexpected arguments %q; use -debug=false for a boolean flag", fl.Args())
	}
	debugFlag := false
	fl.Visit(func(f *flag.Flag) { debugFlag = debugFlag || f.Name == "debug" })
	cfg, warnings, err := config.Load(*path)
	if err != nil {
		return nil, "", err
	}
	level, _ := config.ParseLogLevel(cfg.Server.LogLevel) // checked by Load
	slog.SetDefault(slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level})))
	if debugFlag {
		slog.Warn("flag -debug is ignored and has no effect, use log_level in the config")
	}
	for _, w := range warnings {
		slog.Warn(w)
	}
	return cfg, *path, nil
}

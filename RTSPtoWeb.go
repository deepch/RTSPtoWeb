package main

import (
	"context"
	"errors"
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

	"github.com/deepch/RTSPtoWeb/internal/catalog"
	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/httpapi"
	"golang.org/x/crypto/acme/autocert"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("RTSPtoWeb", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	configPath := fs.String("config", "config.json", "config file")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, warnings, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	installLog(cfg.Server)
	for _, w := range warnings {
		slog.Warn(w.String())
	}

	cat, err := catalog.Open(*configPath, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "catalog: %v\n", err)
		return 1
	}
	defer cat.Close()

	web, err := httpapi.New(cat, "web")
	if err != nil {
		fmt.Fprintf(os.Stderr, "http: %v\n", err)
		return 1
	}
	defer web.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	httpSrv := &http.Server{Addr: cfg.Server.HTTPPort, Handler: web}
	errc := make(chan error, 2)
	go func() {
		err := httpSrv.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
			return
		}
		errc <- nil
	}()

	var tlsSrv *http.Server
	if cfg.Server.HTTPS {
		if cfg.Server.HTTPSAutoTLS {
			go func() {
				errc <- listenAutoTLS(cfg.Server, web)
			}()
		} else {
			tlsSrv = &http.Server{Addr: cfg.Server.HTTPSPort, Handler: web}
			go func() {
				err := tlsSrv.ListenAndServeTLS(cfg.Server.HTTPSCert, cfg.Server.HTTPSKey)
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					errc <- err
					return
				}
				errc <- nil
			}()
		}
	}

	slog.Info("http listen", "addr", cfg.Server.HTTPPort)
	select {
	case <-ctx.Done():
		slog.Info("signal, shutting down")
	case err := <-errc:
		if err != nil {
			fmt.Fprintf(os.Stderr, "listen: %v\n", err)
			shutdown(httpSrv, tlsSrv)
			return 1
		}
	}
	shutdown(httpSrv, tlsSrv)
	return 0
}

func shutdown(servers ...*http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, srv := range servers {
		if srv == nil {
			continue
		}
		_ = srv.Shutdown(ctx)
	}
}

func listenAutoTLS(srv config.Server, h http.Handler) error {
	if srv.HTTPSAutoTLSName == "" {
		return errors.New("https_auto_tls_name is empty")
	}
	errc := make(chan error, 2)
	plain := &http.Server{
		Addr:              ":http",
		Handler:           redirectHTTPS(srv.HTTPSAutoTLSName),
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		errc <- plain.ListenAndServe()
	}()
	secure := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		errc <- secure.Serve(autocert.NewListener(srv.HTTPSAutoTLSName))
	}()
	err := <-errc
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// redirectHTTPS is the port 80 handler. The browser is sent to https and
// https_auto_tls_name. The path and query are kept. r.Host and r.URL.Host
// are not used, so a spoofed Host cannot take the query to another site.
func redirectHTTPS(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := "/"
		query := ""
		if r != nil && r.URL != nil {
			if p := r.URL.EscapedPath(); p != "" {
				path = p
			}
			query = r.URL.RawQuery
		}
		if path == "" || path[0] != '/' {
			path = "/" + path
		}
		target := "https://" + name + path
		if query != "" {
			target += "?" + query
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

// installLog applies debug and log_level. debug false discards process logs,
// which is what the old server did. The config package does not install one.
func installLog(srv config.Server) {
	if !srv.Debug {
		log.SetOutput(io.Discard)
		slog.SetDefault(slog.New(slog.DiscardHandler))
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: srv.LogLevel})))
}

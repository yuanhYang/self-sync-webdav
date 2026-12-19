package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"self-sync-webdav/backend/internal/storage"
	"self-sync-webdav/backend/internal/web"
)

const (
	healthPath                = "/api/v1/health"
	readyPath                 = "/api/v1/ready"
	listenPort                = "8080"
	listenAddr                = ":" + listenPort
	defaultRequestReadTimeout = 10 * time.Minute
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 {
		if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
			if err := probeReadiness(); err != nil {
				slog.Error("health check failed", "error", err)
				os.Exit(1)
			}
			return
		}
		if os.Args[1] == "verify-backup" && (len(os.Args) == 3 || len(os.Args) == 4) {
			restoredDir := ""
			if len(os.Args) == 4 {
				restoredDir = os.Args[3]
			}
			files, err := storage.VerifyBackup(ctx, os.Args[2], restoredDir)
			if err != nil {
				slog.Error("backup verification failed", "error", err)
				os.Exit(1)
			}
			slog.Info("backup SHA-256 verified", "files", files)
			return
		}
		slog.Error("usage: self-sync-webdav [healthcheck | verify-backup SNAPSHOT [RESTORED_DATA_DIR]]")
		os.Exit(2)
	}

	if err := serve(ctx); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

type applicationState struct {
	mu  sync.RWMutex
	app *application
}

func (s *applicationState) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, "ok")
	})
	mux.HandleFunc("GET "+readyPath, s.readiness)
	mux.HandleFunc("/", s.serveApplication)
	return mux
}

func (s *applicationState) readiness(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case s.app == nil:
		writeStatus(w, http.StatusServiceUnavailable, "initializing")
	case s.app.store.RecoveryRequired():
		writeStatus(w, http.StatusServiceUnavailable, "recovery_required")
	default:
		writeStatus(w, http.StatusOK, "ok")
	}
}

func (s *applicationState) serveApplication(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.app == nil {
		if web.CanServeWhileInitializing(r) {
			web.Handler().ServeHTTP(w, r)
			return
		}
		writeStatus(w, http.StatusServiceUnavailable, "initializing")
		return
	}
	s.app.handler.ServeHTTP(w, r)
}

func (s *applicationState) close() error {
	// Handler locks cover the final audit writes, including after forced connection closure.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.app == nil {
		return nil
	}
	app := s.app
	s.app = nil
	return app.Close()
}

func writeStatus(w http.ResponseWriter, status int, state string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	code := 0
	if status != http.StatusOK {
		code = status
	}
	if _, err := fmt.Fprintf(w, "{\"code\":%d,\"message\":%q,\"data\":{\"status\":%q}}\n", code, state, state); err != nil {
		slog.Debug("writing status response", "error", err)
	}
}

func serve(ctx context.Context) error {
	readTimeout, err := requestReadTimeout()
	if err != nil {
		return err
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return err
	}
	return serveOnListener(ctx, listener, openApplication, readTimeout, 10*time.Second)
}

func requestReadTimeout() (time.Duration, error) {
	value := os.Getenv("REQUEST_READ_TIMEOUT")
	if value == "" {
		return defaultRequestReadTimeout, nil
	}
	timeout, err := time.ParseDuration(value)
	// The Caddyfile adds one minute so the backend has time to return 408.
	if err != nil || timeout <= 0 || timeout > time.Duration(math.MaxInt64)-time.Minute {
		return 0, fmt.Errorf("REQUEST_READ_TIMEOUT must be a positive duration such as 10m with room for Caddy's one-minute margin")
	}
	return timeout, nil
}

func newHTTPServer(handler http.Handler, readTimeout time.Duration) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: min(10*time.Second, readTimeout),
		ReadTimeout:       readTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

func serveOnListener(ctx context.Context, listener net.Listener, open func(context.Context) (*application, error), readTimeout, shutdownTimeout time.Duration) (err error) {
	var state applicationState
	server := newHTTPServer(state.routes(), readTimeout)
	// serveCtx, not ctx: canceling the parent must still stop the server, and the
	// goroutine below cancels this derived context when Serve returns.
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	finished := make(chan error, 1)
	go func() {
		slog.Info("HTTP server starting", "address", listener.Addr().String())
		finished <- server.Serve(listener)
		stopServing()
	}()
	defer func() {
		shutdownCtx, stopShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
		defer stopShutdown()
		if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
			err = errors.Join(err, fmt.Errorf("shutdown: %w", shutdownErr), server.Close())
		}
		if serveErr := <-finished; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		if closeErr := state.close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close application: %w", closeErr))
		}
	}()

	app, err := open(serveCtx)
	if err != nil {
		if serveCtx.Err() != nil && errors.Is(err, context.Canceled) {
			return nil
		}
		return fmt.Errorf("initialize application: %w", err)
	}
	state.mu.Lock()
	state.app = app
	state.mu.Unlock()
	<-serveCtx.Done()
	return nil
}

func probeReadiness() error {
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", listenPort) + readyPath)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d", response.StatusCode)
	}
	return nil
}

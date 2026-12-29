package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// shutdownTimeout bounds the graceful shutdown of both listeners.
const shutdownTimeout = 15 * time.Second

// serveHTTPOptions carries the transport-readiness boundary and test-only
// synchronization hooks for serveHTTP. Production callers leave the hooks nil.
type serveHTTPOptions struct {
	// beforeServe runs after every listener is bound and before they begin
	// serving, and before transport readiness is signalled.
	beforeServe func(context.Context)
	// onReady runs once both listeners are bound and before their serving
	// goroutines start, so transport admission is published before request
	// handlers are exposed. A bind failure never reaches it.
	onReady func()
}

// serveHTTP runs the main HTTP(S) server and, in autocert mode, the ACME
// challenge server, then shuts both down gracefully. It blocks until either the
// stop channel is closed (signal-driven shutdown) or a listener fails to bind /
// serve, whichever comes first.
//
// Both listeners are bound before either serves and both push a non-
// http.ErrServerClosed error onto a shared error channel, so a permission-denied
// on :80 (a non-root autocert deployment) aborts startup instead of leaving a
// tls=true process that can never provision. Both are shut down together so
// neither listener leaks.
//
// challengeSrv may be nil (cert/key or disabled mode); when present it is the
// ACME HTTP-01 server produced by buildTLSConfig.
func serveHTTP(ctx context.Context, logger *slog.Logger, srv, challengeSrv *http.Server, stop <-chan struct{}) error {
	return serveHTTPWithOptions(ctx, logger, srv, challengeSrv, stop, serveHTTPOptions{})
}

func serveHTTPWithOptions(ctx context.Context, logger *slog.Logger, srv, challengeSrv *http.Server, stop <-chan struct{}, opts serveHTTPOptions) error {
	// Buffered for both potential producers so a send never blocks after the
	// select has already returned.
	errCh := make(chan error, 2)

	var challengeListener net.Listener
	if challengeSrv != nil {
		ln, err := net.Listen("tcp", challengeSrv.Addr)
		if err != nil {
			return fmt.Errorf("ACME challenge server error: %w", err)
		}
		challengeListener = ln
	}
	mainListener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		if challengeListener != nil {
			_ = challengeListener.Close()
		}
		return fmt.Errorf("server error: %w", err)
	}
	if opts.beforeServe != nil {
		opts.beforeServe(ctx)
	}
	// Cancellation or a stop request before serving begins must not signal
	// readiness or admit workers.
	select {
	case <-ctx.Done():
		_ = mainListener.Close()
		if challengeListener != nil {
			_ = challengeListener.Close()
		}
		return nil
	case <-stop:
		_ = mainListener.Close()
		if challengeListener != nil {
			_ = challengeListener.Close()
		}
		return nil
	default:
	}

	// Publish transport admission after successful listener setup and before
	// either serving goroutine can expose handlers. A request that reaches the
	// live listener then always observes an admitted stack.
	if opts.onReady != nil {
		opts.onReady()
	}

	if challengeSrv != nil {
		go func() {
			logger.Info("ACME challenge server starting", "addr", challengeSrv.Addr)
			if err := challengeSrv.Serve(challengeListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("ACME challenge server error: %w", err)
			}
		}()
	}

	go func() {
		serveTLS := srv.TLSConfig != nil
		logger.Info("server starting", "addr", srv.Addr, "tls", serveTLS)
		var err error
		if serveTLS {
			// Cert/key (or autocert) come from srv.TLSConfig, so the file
			// arguments are empty.
			err = srv.ServeTLS(mainListener, "", "")
		} else {
			err = srv.Serve(mainListener)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("server error: %w", err)
		}
	}()

	var serveErr error
	select {
	case <-stop:
	case <-ctx.Done():
	case serveErr = <-errCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	logger.Info("shutting down server")
	if challengeSrv != nil {
		if err := challengeSrv.Shutdown(shutdownCtx); err != nil {
			logger.Error("ACME challenge server shutdown", "error", err)
		}
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Prefer the original serve error, if any, over a shutdown error.
		if serveErr == nil {
			serveErr = fmt.Errorf("server shutdown: %w", err)
		}
	}

	if serveErr != nil {
		return serveErr
	}
	logger.Info("server stopped gracefully")
	return nil
}

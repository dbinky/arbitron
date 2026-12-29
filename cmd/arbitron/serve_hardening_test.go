package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeHTTPWithOptions_BindFailuresNeverAdmitAndReleaseListeners(t *testing.T) {
	t.Run("main bind failure releases the challenge listener", func(t *testing.T) {
		occupied, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer occupied.Close()
		challengeAddr := listenAddr(t)
		beforeServe, onReady := false, false

		err = serveHTTPWithOptions(context.Background(), slog.Default(),
			&http.Server{Addr: occupied.Addr().String()},
			&http.Server{Addr: challengeAddr},
			make(chan struct{}),
			serveHTTPOptions{
				beforeServe: func(context.Context) { beforeServe = true },
				onReady:     func() { onReady = true },
			})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "server error")
		assert.False(t, beforeServe, "a failed bind never reaches beforeServe")
		assert.False(t, onReady, "a failed bind never signals readiness")
		ln, lerr := net.Listen("tcp", challengeAddr)
		require.NoError(t, lerr, "the bound challenge listener is closed on main bind failure")
		_ = ln.Close()
	})

	t.Run("challenge bind failure leaves the main port unused", func(t *testing.T) {
		occupied, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer occupied.Close()
		mainAddr := listenAddr(t)
		onReady := false

		err = serveHTTPWithOptions(context.Background(), slog.Default(),
			&http.Server{Addr: mainAddr},
			&http.Server{Addr: occupied.Addr().String()},
			make(chan struct{}),
			serveHTTPOptions{onReady: func() { onReady = true }})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ACME challenge server error")
		assert.False(t, onReady, "a failed challenge bind never signals readiness")
		ln, lerr := net.Listen("tcp", mainAddr)
		require.NoError(t, lerr, "the main listener is not bound after challenge bind failure")
		_ = ln.Close()
	})
}

func TestServeHTTPWithOptions_StopOrCancelBeforeServingNeverAdmits(t *testing.T) {
	for name, inputs := range map[string]func() (context.Context, chan struct{}, func()){
		"stop": func() (context.Context, chan struct{}, func()) {
			stop := make(chan struct{})
			close(stop)
			return context.Background(), stop, func() {}
		},
		"context": func() (context.Context, chan struct{}, func()) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, make(chan struct{}), cancel
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, stop, cleanup := inputs()
			defer cleanup()
			addr := listenAddr(t)
			beforeServe, onReady := false, false
			err := serveHTTPWithOptions(ctx, slog.Default(), &http.Server{Addr: addr}, nil, stop,
				serveHTTPOptions{
					beforeServe: func(context.Context) { beforeServe = true },
					onReady:     func() { onReady = true },
				})
			require.NoError(t, err)
			assert.True(t, beforeServe, "the listeners are bound before the stop check")
			assert.False(t, onReady, "pre-serve shutdown never signals readiness")
			ln, lerr := net.Listen("tcp", addr)
			require.NoError(t, lerr, "the main listener is released")
			_ = ln.Close()
		})
	}
}

// Admission is published after listener setup and before the serving
// goroutines expose handlers: while onReady is still running no HTTP request
// can complete, even though the listener is already bound. Once onReady
// returns, the same request is served.
func TestServeHTTPWithOptions_ReadyPublishedBeforeHandlersServe(t *testing.T) {
	addr := listenAddr(t)
	srv := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	stop := make(chan struct{})
	readyEntered := make(chan struct{})
	releaseReady := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- serveHTTPWithOptions(context.Background(), slog.Default(), srv, nil, stop, serveHTTPOptions{
			onReady: func() {
				close(readyEntered)
				<-releaseReady
			},
		})
	}()
	select {
	case <-readyEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("onReady was not reached after listener setup")
	}
	earlyClient := &http.Client{Timeout: 150 * time.Millisecond}
	if resp, err := earlyClient.Get("http://" + addr + "/"); err == nil {
		resp.Body.Close()
		t.Fatal("a request was served while onReady was still publishing admission")
	}
	close(releaseReady)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://" + addr + "/")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	close(stop)
	require.NoError(t, <-served)
}

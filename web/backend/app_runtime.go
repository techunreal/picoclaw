package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/web/backend/utils"
)

const (
	browserDelay    = 500 * time.Millisecond
	shutdownTimeout = 15 * time.Second
)

// launcherPages are the HTTP servers of the launcher. A restart closes them and opens
// them again when the new launcher does not work.
type launcherPages struct {
	mu      sync.Mutex
	content http.Handler
	servers []*http.Server
}

var pages launcherPages

func (p *launcherPages) handler() http.Handler {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.content
}

func (p *launcherPages) serve(handler http.Handler, listeners []net.Listener) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.content = handler
	for _, ln := range listeners {
		srv := newLauncherHTTPServer(handler)
		p.servers = append(p.servers, srv)
		go func() {
			logger.InfoC("web", fmt.Sprintf("Server listening on %s", ln.Addr().String()))
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Fatalf("Server failed to start on %s: %v", ln.Addr().String(), err)
			}
		}()
	}
}

// close gives up the port at once and waits up to timeout for running requests.
func (p *launcherPages) close(timeout time.Duration) {
	p.mu.Lock()
	servers := p.servers
	p.servers = nil
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, srv := range servers {
		wg.Go(func() {
			// Disable keep-alive to allow graceful shutdown
			srv.SetKeepAlivesEnabled(false)
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			err := srv.Shutdown(ctx)
			switch {
			case err == nil:
				logger.Infof("Server shutdown completed successfully")
			case errors.Is(err, context.DeadlineExceeded):
				// Expected with long-running connections, so not an error.
				logger.Infof("Server shutdown timeout after %v, forcing close", timeout)
				_ = srv.Close()
			default:
				logger.Errorf("Server shutdown error: %v", err)
			}
		})
	}
	wg.Wait()
}

// shutdownApp gracefully shuts down all server components and resources.
// It performs the following shutdown sequence:
//   - Shuts down the API handler to close all active SSE (Server-Sent Events) connections
//   - Disables HTTP keep-alive to prevent new connections during shutdown
//   - Attempts graceful HTTP server shutdown with timeout
//   - Logs shutdown status at appropriate log levels
//
// The function handles timeout errors gracefully by logging them at info level
// since context.DeadlineExceeded is expected when there are active long-running
// connections (such as SSE streams).
//
// This function should be called during application termination to ensure
// clean resource cleanup and proper connection closure.
func shutdownApp() {
	// First, shutdown API handler to close all SSE connections
	if apiHandler != nil {
		apiHandler.Shutdown()
	}

	pages.close(shutdownTimeout)
	if browserSessions != nil {
		browserSessions.Flush()
	}
}

func openBrowser() error {
	target := browserLaunchURL
	if target == "" {
		target = serverAddr
	}
	if target == "" {
		return fmt.Errorf("server address not set")
	}
	return openURL(target)
}

// openURL is replaced in tests.
var openURL = utils.OpenBrowser

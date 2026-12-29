package common

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var errStreamStartTimeout = errors.New("timeout waiting for the response to start")

// DoStreamRequest sends a streaming request. client.Timeout would also cut off a
// long answer that is still arriving, so it only covers the wait for the
// response headers here. The caller must call the returned function when it has
// finished reading the body.
func DoStreamRequest(client *http.Client, req *http.Request) (*http.Response, func(), error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	done := func() { cancel(nil) }
	if client.Timeout > 0 {
		timer := time.AfterFunc(client.Timeout, func() { cancel(errStreamStartTimeout) })
		defer timer.Stop()
	}
	streamClient := &http.Client{Transport: client.Transport}
	resp, err := streamClient.Do(req.WithContext(ctx))
	if err != nil {
		if context.Cause(ctx) == errStreamStartTimeout {
			err = errStreamStartTimeout
		}
		done()
		return nil, nil, fmt.Errorf("failed to send request: %w", err)
	}
	return resp, done, nil
}

// StreamIdleTimeout is how long a stream may be silent. A model that is given more time for a
// request than usual also gets it here: a slow one says nothing while it reads a long prompt.
func StreamIdleTimeout(client *http.Client, usual time.Duration) time.Duration {
	return max(usual, client.Timeout)
}

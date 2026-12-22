package utils

import (
	"context"
	"encoding/json"
	"errors"
	"net"
)

// ErrorForLog describes a failed web request without anything the user typed.
// HTTP errors contain the full URL, and servers often repeat the request in
// their answer, so only known safe parts are used. An error can provide its own
// safe text with a LogText method.
func ErrorForLog(err error) string {
	if err == nil {
		return ""
	}
	var own interface{ LogText() string }
	if errors.As(err, &own) {
		return own.LogText()
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	// Addresses and the system's reason, for example "dial tcp 1.2.3.4:443: refused".
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Error()
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return "timeout"
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
		return "invalid JSON in the response"
	}
	return "request failed"
}

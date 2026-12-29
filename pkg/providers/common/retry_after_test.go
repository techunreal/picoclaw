package common

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPErrorKnowsHowLongToWait(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value, date string
		want        time.Duration
	}{
		{"5", "", 5 * time.Second},
		{" 120 ", "", 2 * time.Minute},
		{now.Add(30 * time.Second).Format(http.TimeFormat), now.Format(http.TimeFormat), 30 * time.Second},
		{now.Add(-time.Hour).Format(http.TimeFormat), now.Format(http.TimeFormat), 0},
		{"", "", 0},
		{"soon", "", 0},
		{"-5", "", 0},
		{"0", "", 0},
		{"1.5", "", 0},
	} {
		for _, contentType := range []string{"application/json", "text/html"} { // a proxy sends a page
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", contentType)
				if tc.date != "" {
					w.Header().Set("Date", tc.date)
				}
				w.Header().Set("Retry-After", tc.value)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			resp, err := http.Get(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			var httpErr *HTTPError
			if !errors.As(HandleErrorResponse(resp, server.URL), &httpErr) || httpErr.RetryAfter != tc.want {
				t.Errorf("%q: %v, want %v", tc.value, httpErr.RetryAfter, tc.want)
			}
			resp.Body.Close()
			server.Close()
		}
	}
	// A number that does not fit is a long time, not a short one.
	if wait, ok := RetryAfter(http.Header{"Retry-After": {"9223372036854775807"}}); !ok || wait < 24*time.Hour {
		t.Errorf("%v, %v", wait, ok)
	}
}

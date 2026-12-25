package middleware

import "net/http"

// ReferrerPolicySameOrigin sets Referrer-Policy: same-origin on every response, so
// that paths and query parameters never reach other sites in the Referer header.
//
// It must not be no-referrer: Firefox and Safari then send "Origin: null" with POST
// requests that are not in "cors" mode, and OwnPageOnly would refuse PicoClaw's own
// page over plain HTTP, where there is no Sec-Fetch-Site either.
func ReferrerPolicySameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

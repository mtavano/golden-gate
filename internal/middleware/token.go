package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
)

// GatewayTokenHeader is the header callers must send to use the proxy.
const GatewayTokenHeader = "X-Golden-Gate-Token"

// TokenAuth requires header to carry token. The header is removed before the
// request reaches next, so it is never forwarded upstream nor persisted. If
// token is empty every request gets 503: an unconfigured gateway must not
// turn into an open proxy.
func TokenAuth(next http.Handler, header, token string) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" {
			http.Error(w, "Gateway disabled: token not configured", http.StatusServiceUnavailable)
			return
		}

		got := r.Header.Get(header)
		r.Header.Del(header)

		// Hash both sides so the comparison is constant time regardless of
		// the supplied length.
		gotSum := sha256.Sum256([]byte(got))
		if got == "" || subtle.ConstantTimeCompare(gotSum[:], want[:]) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		next.ServeHTTP(w, r)
	})
}

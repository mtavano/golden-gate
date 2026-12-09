// Package middleware provides small, dependency-free HTTP middlewares
// used across Golden Gate's internal HTTP surfaces (e.g. the dashboard).
// Each middleware is a plain net/http.Handler wrapper.
package middleware

import (
	"fmt"
	"net/http"
)

// CredentialChecker reports whether user/pass are valid. Implementations must
// compare in constant time.
type CredentialChecker func(user, pass string) bool

// BasicAuth wraps next with HTTP Basic Auth. Realm is shown in the browser
// prompt; check decides whether the supplied credentials are valid.
func BasicAuth(next http.Handler, realm string, check CredentialChecker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || !check(user, pass) {
			unauthorized(w, realm)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter, realm string) {
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm=%q, charset="UTF-8"`, realm))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
}

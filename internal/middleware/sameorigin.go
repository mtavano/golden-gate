package middleware

import (
	"net/http"
	"net/url"
)

// SameOrigin rejects state-changing requests sent from another site. The
// browser attaches the session cookie automatically, so without this a page
// could submit a form to the dashboard on the admin's behalf (CSRF). The
// cookie is also SameSite=Lax; this check is defense in depth.
// Safe methods pass through untouched.
func SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		// Modern browsers send Sec-Fetch-Site; trust it when present.
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
			if site != "same-origin" && site != "none" {
				http.Error(w, "Cross-site request rejected", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// Fallback: Origin must match the Host we were reached on. Requests
		// with neither header (curl, scripts) are not browser CSRF vectors.
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host {
				http.Error(w, "Cross-site request rejected", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

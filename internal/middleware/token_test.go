package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenAuth(t *testing.T) {
	var forwarded string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = r.Header.Get(GatewayTokenHeader)
		w.WriteHeader(http.StatusTeapot)
	})

	cases := []struct {
		name       string
		configured string
		sent       string
		want       int
	}{
		{"not configured", "", "anything", http.StatusServiceUnavailable},
		{"missing header", "s3cret", "", http.StatusUnauthorized},
		{"wrong token", "s3cret", "nope", http.StatusUnauthorized},
		{"prefix of token", "s3cret", "s3c", http.StatusUnauthorized},
		{"valid token", "s3cret", "s3cret", http.StatusTeapot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forwarded = "unset"
			req := httptest.NewRequest(http.MethodGet, "/buda/markets", nil)
			if tc.sent != "" {
				req.Header.Set(GatewayTokenHeader, tc.sent)
			}
			rr := httptest.NewRecorder()
			TokenAuth(next, GatewayTokenHeader, tc.configured).ServeHTTP(rr, req)

			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d", rr.Code, tc.want)
			}
			if tc.want == http.StatusTeapot && forwarded != "" {
				t.Fatalf("token leaked to next handler: %q", forwarded)
			}
		})
	}
}

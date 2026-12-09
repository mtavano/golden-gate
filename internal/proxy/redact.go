package proxy

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const redacted = "[REDACTED]"

// redactedHeaders lists header names whose values are replaced in the stored
// RequestLog. Upstreams still receive the real values.
var redactedHeaders = map[string]struct{}{
	"authorization":       {},
	"cookie":              {},
	"set-cookie":          {},
	"proxy-authorization": {},
	"x-api-key":           {},
	"x-auth-token":        {},
	"x-access-token":      {},
}

// redactHeaders returns a copy of h with sensitive values replaced.
func redactHeaders(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vs := range h {
		if _, sensitive := redactedHeaders[strings.ToLower(k)]; sensitive {
			out[k] = []string{redacted}
			continue
		}
		out[k] = slices.Clone(vs)
	}
	return out
}

// Query keys matched exactly (after normalization) or by substring.
var (
	sensitiveQueryKeys = map[string]struct{}{
		"key": {}, "sig": {}, "pwd": {}, "pass": {}, "code": {}, "auth": {},
	}
	sensitiveQueryFragments = []string{
		"token", "secret", "password", "passwd", "apikey", "signature", "credential", "authorization", "session",
	}
)

func isSensitiveQueryKey(k string) bool {
	n := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(k))
	if _, ok := sensitiveQueryKeys[n]; ok {
		return true
	}
	for _, f := range sensitiveQueryFragments {
		if strings.Contains(n, f) {
			return true
		}
	}
	return false
}

// redactQuery returns a copy of q with credential-looking values replaced.
// Only the stored copy is redacted; the upstream gets the original URL.
func redactQuery(q url.Values) url.Values {
	if q == nil {
		return nil
	}
	out := make(url.Values, len(q))
	for k, vs := range q {
		if isSensitiveQueryKey(k) {
			out[k] = []string{redacted}
			continue
		}
		out[k] = slices.Clone(vs)
	}
	return out
}

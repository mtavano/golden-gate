package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtavano/golden-gate/internal/models"
)

// fakeRecorder keeps every persisted log in memory.
type fakeRecorder struct {
	mu   sync.Mutex
	logs []*models.RequestLog
}

func (f *fakeRecorder) AddRequest(l *models.RequestLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, l)
	return nil
}

func (f *fakeRecorder) only(t *testing.T) *models.RequestLog {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.logs) != 1 {
		t.Fatalf("expected exactly 1 stored log, got %d", len(f.logs))
	}
	return f.logs[0]
}

func newTestProxy(target string, max int, rec Recorder) *Proxy {
	return NewProxy(&Config{
		ServiceName:  "test",
		BasePrefix:   "/test",
		Target:       target,
		MaxBodyBytes: max,
	}, rec)
}

// The upstream must never receive Accept-Encoding, so it answers with an
// identity body and the stored copy is readable.
func TestProxyStripsAcceptEncoding(t *testing.T) {
	var got string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Accept-Encoding")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	rec := &fakeRecorder{}
	req := httptest.NewRequest(http.MethodGet, "/test/health", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	rr := httptest.NewRecorder()
	newTestProxy(upstream.URL, 0, rec).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if got != "" {
		t.Fatalf("upstream got Accept-Encoding %q", got)
	}
	if body := string(rec.only(t).Response.Body); body != `{"ok":true}` {
		t.Fatalf("stored body %q", body)
	}
}

// Prefix is stripped, target path and query are kept, client query is appended.
func TestProxyRewritesPathAndQuery(t *testing.T) {
	var gotURL string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.URL.RequestURI()
	}))
	defer upstream.Close()

	req := httptest.NewRequest(http.MethodGet, "/test/markets/btc-clp?limit=5", nil)
	newTestProxy(upstream.URL+"/api/v2?v=1", 0, &fakeRecorder{}).ServeHTTP(httptest.NewRecorder(), req)

	if want := "/api/v2/markets/btc-clp?v=1&limit=5"; gotURL != want {
		t.Fatalf("upstream URL = %q, want %q", gotURL, want)
	}
}

// Bodies larger than MaxBodyBytes reach the upstream and the client whole;
// only the stored copy is cut and flagged.
func TestProxyStreamsLargeBodiesAndTruncatesStoredCopy(t *testing.T) {
	const max = 1024
	reqPayload := bytes.Repeat([]byte("a"), 3<<20)
	respPayload := bytes.Repeat([]byte("b"), 2<<20)

	var upstreamGot int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		upstreamGot = int(n)
		_, _ = w.Write(respPayload)
	}))
	defer upstream.Close()

	rec := &fakeRecorder{}
	req := httptest.NewRequest(http.MethodPost, "/test/upload", bytes.NewReader(reqPayload))
	rr := httptest.NewRecorder()
	newTestProxy(upstream.URL, max, rec).ServeHTTP(rr, req)

	if upstreamGot != len(reqPayload) {
		t.Fatalf("upstream received %d bytes, want %d", upstreamGot, len(reqPayload))
	}
	if rr.Body.Len() != len(respPayload) {
		t.Fatalf("client received %d bytes, want %d", rr.Body.Len(), len(respPayload))
	}

	l := rec.only(t)
	if len(l.Body) != max || !l.BodyTruncated {
		t.Fatalf("stored request body: len=%d truncated=%v", len(l.Body), l.BodyTruncated)
	}
	if len(l.Response.Body) != max || !l.Response.BodyTruncated {
		t.Fatalf("stored response body: len=%d truncated=%v", len(l.Response.Body), l.Response.BodyTruncated)
	}
}

// Credentials in the query are forwarded but never stored.
func TestProxyRedactsSensitiveQueryParams(t *testing.T) {
	var upstreamKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamKey = r.URL.Query().Get("api_key")
	}))
	defer upstream.Close()

	rec := &fakeRecorder{}
	req := httptest.NewRequest(http.MethodGet, "/test/x?api_key=s3cr3t&access_token=t0k&page=2", nil)
	req.Header.Set("Authorization", "Bearer abc")
	newTestProxy(upstream.URL, 0, rec).ServeHTTP(httptest.NewRecorder(), req)

	if upstreamKey != "s3cr3t" {
		t.Fatalf("upstream must get the real api_key, got %q", upstreamKey)
	}
	l := rec.only(t)
	if l.Query["api_key"][0] != redacted || l.Query["access_token"][0] != redacted {
		t.Fatalf("query not redacted: %v", l.Query)
	}
	if l.Query["page"][0] != "2" {
		t.Fatalf("non-sensitive param altered: %v", l.Query)
	}
	if l.Headers["Authorization"][0] != redacted {
		t.Fatalf("authorization not redacted: %v", l.Headers)
	}
}

// An unreachable upstream answers 502 and is still recorded.
func TestProxyRecordsUpstreamFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target := upstream.URL
	upstream.Close()

	rec := &fakeRecorder{}
	rr := httptest.NewRecorder()
	newTestProxy(target, 0, rec).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/test/x", nil))

	if rr.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rr.Code)
	}
	if rec.only(t).Response.StatusCode != http.StatusBadGateway {
		t.Fatal("failure not recorded as 502")
	}
}

// The upstream timeout bounds waiting for headers.
func TestProxyUpstreamTimeout(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer upstream.Close()
	defer close(release)

	p := NewProxy(&Config{
		ServiceName: "test",
		BasePrefix:  "/test",
		Target:      upstream.URL,
		Transport:   NewTransport(100 * time.Millisecond),
	}, &fakeRecorder{})

	start := time.Now()
	rr := httptest.NewRecorder()
	p.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/test/slow", nil))

	if rr.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rr.Code)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout was not applied")
	}
}

func TestCaptureKeepsPrefix(t *testing.T) {
	c := newCapture(5)
	_, _ = c.Write([]byte("abc"))
	_, _ = c.Write([]byte("defg"))
	_, _ = c.Write([]byte("h"))
	b, tr := c.snapshot()
	if string(b) != "abcde" || !tr {
		t.Fatalf("got %q truncated=%v", b, tr)
	}
}

func TestIsSensitiveQueryKey(t *testing.T) {
	for _, k := range []string{"api_key", "apiKey", "X-API-KEY", "token", "access_token", "client_secret", "password", "sig", "code", "key"} {
		if !isSensitiveQueryKey(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"page", "limit", "market", "currency", "monkey"} {
		if isSensitiveQueryKey(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}

// Sanity check that the stored URL never carries the query string.
func TestStoredURLHasNoQuery(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()

	rec := &fakeRecorder{}
	req := httptest.NewRequest(http.MethodGet, "/test/x?token=abc", nil)
	newTestProxy(upstream.URL, 0, rec).ServeHTTP(httptest.NewRecorder(), req)

	if strings.Contains(rec.only(t).URL, "abc") {
		t.Fatalf("stored URL leaks query: %s", rec.only(t).URL)
	}
}

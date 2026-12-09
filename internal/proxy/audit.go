package proxy

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mtavano/golden-gate/internal/models"
	"go.uber.org/zap"
)

type exchangeKey struct{}

// exchange carries the audit state of one proxied request across the
// ReverseProxy pipeline (ServeHTTP -> Transport -> response body Close).
type exchange struct {
	startedAt time.Time
	log       *models.RequestLog
	reqBody   *capture
}

// finish fills the duration, the captured request body and the response.
func (ex *exchange) finish(resp *models.ResponseLog) {
	ex.log.DurationMs = time.Since(ex.startedAt).Milliseconds()
	if ex.reqBody != nil {
		ex.log.Body, ex.log.BodyTruncated = ex.reqBody.snapshot()
	}
	ex.log.Response = resp
}

// auditTransport wraps the upstream transport. It never reads the response
// body itself: it wraps it so bytes are captured (up to maxBytes) while they
// stream to the client, and the log is persisted when the body is closed.
type auditTransport struct {
	base     http.RoundTripper
	recorder Recorder
	logger   *zap.Logger
	maxBytes int
}

func (t *auditTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err // ReverseProxy.ErrorHandler records the failure.
	}

	ex, ok := req.Context().Value(exchangeKey{}).(*exchange)
	if !ok {
		return resp, nil
	}

	// Copy headers now: ReverseProxy mutates resp.Header afterwards.
	status := resp.StatusCode
	headers := redactHeaders(resp.Header)
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	captured := newCapture(t.maxBytes)

	resp.Body = &teeBody{
		rc:      resp.Body,
		capture: captured,
		onClose: func() {
			body, truncated := captured.snapshot()
			if encoding == "gzip" {
				// Upstream ignored our identity request. The client gets the
				// original gzip stream; we store what we can decode.
				body = gunzipPrefix(body, t.maxBytes)
			}
			ex.finish(&models.ResponseLog{
				StatusCode:    status,
				Headers:       headers,
				Body:          body,
				BodyTruncated: truncated,
			})

			t.logger.Info("response received",
				zap.String("service", ex.log.ServiceName),
				zap.Int("status", status),
				zap.Int64("duration_ms", ex.log.DurationMs),
				zap.String("url", req.URL.String()),
			)
			if err := t.recorder.AddRequest(ex.log); err != nil {
				t.logger.Error("failed to store request log", zap.Error(err))
			}
		},
	}
	return resp, nil
}

// capture keeps the first max bytes written to it and drops the rest,
// remembering that it did. It is safe for concurrent use: the transport may
// still be writing the request body while the response is being read.
type capture struct {
	mu        sync.Mutex
	buf       []byte
	max       int
	truncated bool
}

func newCapture(max int) *capture {
	if max <= 0 {
		max = defaultMaxBodyBytes
	}
	return &capture{max: max}
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	room := c.max - len(c.buf)
	if len(p) > room {
		c.truncated = true
		p = p[:max(room, 0)]
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

func (c *capture) snapshot() ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf), c.truncated
}

// teeBody copies everything read from rc into capture and runs onClose once.
type teeBody struct {
	rc      io.ReadCloser
	capture *capture
	onClose func()
	once    sync.Once
}

func (b *teeBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		_, _ = b.capture.Write(p[:n])
	}
	return n, err
}

func (b *teeBody) Close() error {
	err := b.rc.Close()
	if b.onClose != nil {
		b.once.Do(b.onClose)
	}
	return err
}

// gunzipPrefix decodes as much of a (possibly truncated) gzip payload as it
// can, up to max bytes. On a broken stream it returns the raw bytes.
func gunzipPrefix(b []byte, max int) []byte {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return b
	}
	defer zr.Close()
	out, _ := io.ReadAll(io.LimitReader(zr, int64(max)))
	if len(out) == 0 {
		return b
	}
	return out
}

package proxy

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mtavano/golden-gate/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const (
	defaultMaxBodyBytes    = 1 << 20 // 1 MiB
	defaultUpstreamTimeout = 30 * time.Second
)

// Recorder persists a finished request/response exchange.
// *service.RequestSvc satisfies it.
type Recorder interface {
	AddRequest(*models.RequestLog) error
}

type Proxy struct {
	config   *Config
	target   *url.URL
	recorder Recorder
	logger   *zap.Logger
	rp       *httputil.ReverseProxy
}

type Config struct {
	ServiceName  string
	BasePrefix   string
	Target       string
	MaxBodyBytes int
	// Transport is the upstream round tripper. Share one across proxies so
	// connection pools are reused instead of multiplied. Nil builds a new one.
	Transport http.RoundTripper
}

// NewTransport returns the upstream transport: no transparent compression (so
// stored bodies are readable) and a cap on the wait for response headers.
func NewTransport(responseHeaderTimeout time.Duration) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	if responseHeaderTimeout <= 0 {
		responseHeaderTimeout = defaultUpstreamTimeout
	}
	t.ResponseHeaderTimeout = responseHeaderTimeout
	return t
}

func NewProxy(config *Config, recorder Recorder) *Proxy {
	if config.MaxBodyBytes <= 0 {
		config.MaxBodyBytes = defaultMaxBodyBytes
	}
	if config.Transport == nil {
		config.Transport = NewTransport(defaultUpstreamTimeout)
	}

	p := &Proxy{
		config:   config,
		recorder: recorder,
		logger:   newPrettyLogger(),
	}

	// config.Validate already rejected bad targets; a nil target here only
	// happens if NewProxy is misused, and ServeHTTP answers 500 for it.
	if u, err := url.Parse(config.Target); err == nil {
		p.target = u
	}

	p.rp = &httputil.ReverseProxy{
		Director: p.direct,
		Transport: &auditTransport{
			base:     config.Transport,
			recorder: recorder,
			logger:   p.logger,
			maxBytes: config.MaxBodyBytes,
		},
		ErrorHandler: p.handleError,
	}
	return p
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.logger.Info("request received",
		zap.String("service", p.config.ServiceName),
		zap.String("method", r.Method),
		zap.String("path", r.URL.Path),
	)

	if p.target == nil {
		http.Error(w, "Invalid target URL", http.StatusInternalServerError)
		return
	}
	if !strings.HasPrefix(r.URL.Path, p.config.BasePrefix) {
		http.Error(w, "Ruta no válida", http.StatusBadRequest)
		return
	}

	ex := &exchange{
		startedAt: time.Now(),
		log: &models.RequestLog{
			ServiceName: p.config.ServiceName,
			Timestamp:   time.Now(),
			Method:      r.Method,
			URL:         p.target.String() + strings.TrimPrefix(r.URL.Path, p.config.BasePrefix),
			Headers:     redactHeaders(r.Header),
			Query:       redactQuery(r.URL.Query()),
			CreatedAt:   time.Now(),
		},
	}

	// Stream the request body upstream, keeping only the first MaxBodyBytes
	// for the audit copy. Nothing is ever buffered whole in memory.
	if r.Body != nil && r.Body != http.NoBody {
		ex.reqBody = newCapture(p.config.MaxBodyBytes)
		r.Body = &teeBody{rc: r.Body, capture: ex.reqBody}
	}

	ctx := context.WithValue(r.Context(), exchangeKey{}, ex)
	p.rp.ServeHTTP(w, r.WithContext(ctx))
}

// direct rewrites the outbound request: strip the service prefix and point it
// at the target, keeping the target's own path and query.
func (p *Proxy) direct(req *http.Request) {
	t := p.target
	req.URL.Scheme = t.Scheme
	req.URL.Host = t.Host
	req.URL.Path = t.Path + strings.TrimPrefix(req.URL.Path, p.config.BasePrefix)
	req.URL.RawPath = ""
	switch {
	case t.RawQuery == "":
	case req.URL.RawQuery == "":
		req.URL.RawQuery = t.RawQuery
	default:
		req.URL.RawQuery = t.RawQuery + "&" + req.URL.RawQuery
	}
	req.Host = t.Host

	// Force an identity (uncompressed) body so the stored copy is always
	// human-readable; upstreams behind Cloudflare would otherwise answer
	// with brotli/zstd that we cannot decode.
	req.Header.Del("Accept-Encoding")
	if _, ok := req.Header["User-Agent"]; !ok {
		// Match httputil's default: don't let Go add its own User-Agent.
		req.Header.Set("User-Agent", "")
	}

	p.logger.Info("request sending",
		zap.String("service", p.config.ServiceName),
		zap.String("method", req.Method),
		zap.String("url", req.URL.String()),
	)
}

// handleError answers 502 when the upstream is unreachable or times out, and
// still records the attempt so failures show up in the dashboard.
func (p *Proxy) handleError(w http.ResponseWriter, r *http.Request, err error) {
	p.logger.Error("upstream request failed",
		zap.String("service", p.config.ServiceName),
		zap.Error(err),
	)

	if ex, ok := r.Context().Value(exchangeKey{}).(*exchange); ok {
		ex.finish(&models.ResponseLog{
			StatusCode: http.StatusBadGateway,
			Body:       []byte(err.Error()),
		})
		if rerr := p.recorder.AddRequest(ex.log); rerr != nil {
			p.logger.Error("failed to store request log", zap.Error(rerr))
		}
	}
	w.WriteHeader(http.StatusBadGateway)
}

func newPrettyLogger() *zap.Logger {
	encoderConfig := zapcore.EncoderConfig{
		TimeKey:        "timestamp",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
	core := zapcore.NewCore(
		&PrettyJSONEncoder{Encoder: zapcore.NewJSONEncoder(encoderConfig)},
		zapcore.AddSync(os.Stdout),
		zapcore.InfoLevel,
	)
	return zap.New(core, zap.AddCaller())
}

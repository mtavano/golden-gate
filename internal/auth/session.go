package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/query"
)

const (
	// SessionCookie is the dashboard session cookie name.
	SessionCookie = "gg_session"
	// DefaultSessionTTL is how long a login lasts.
	DefaultSessionTTL = 7 * 24 * time.Hour

	secretSettingKey = "session_secret"
	cookiePath       = "/dashboard"
	loginPath        = "/dashboard/login"
)

// Sessions issues and verifies signed session cookies for the dashboard.
//
// A cookie carries the user, its expiry and a fingerprint of the active
// password, signed with HMAC-SHA256. Changing the password changes the
// fingerprint, which logs out every other session at once. The signing
// secret is persisted so logins survive restarts and redeploys.
type Sessions struct {
	admin  *Admin
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewSessions loads the signing secret from the settings table, creating it
// on first boot.
func NewSessions(db storage.Database, admin *Admin, ttl time.Duration) (*Sessions, error) {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	secretHex, ok, err := query.GetSetting(db, secretSettingKey)
	if err != nil {
		return nil, err
	}
	secret, decErr := hex.DecodeString(secretHex)
	if !ok || decErr != nil || len(secret) < 32 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := query.SetSetting(db, secretSettingKey, hex.EncodeToString(secret)); err != nil {
			return nil, err
		}
	}
	return &Sessions{admin: admin, secret: secret, ttl: ttl, now: time.Now}, nil
}

// Issue sets a fresh session cookie for the admin.
func (s *Sessions) Issue(w http.ResponseWriter, r *http.Request) {
	exp := s.now().Add(s.ttl)
	payload := strings.Join([]string{s.admin.User(), strconv.FormatInt(exp.Unix(), 10), s.admin.Fingerprint()}, "|")
	value := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(s.sign(payload))
	http.SetCookie(w, s.cookie(r, value, exp))
}

// Clear removes the session cookie.
func (s *Sessions) Clear(w http.ResponseWriter, r *http.Request) {
	c := s.cookie(r, "", time.Unix(0, 0))
	c.MaxAge = -1
	http.SetCookie(w, c)
}

// Valid reports whether the request carries a live session.
func (s *Sessions) Valid(r *http.Request) bool {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return false
	}
	encPayload, encSig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	payloadBytes, err1 := base64.RawURLEncoding.DecodeString(encPayload)
	sig, err2 := base64.RawURLEncoding.DecodeString(encSig)
	if err1 != nil || err2 != nil {
		return false
	}
	payload := string(payloadBytes)
	if !hmac.Equal(sig, s.sign(payload)) {
		return false
	}

	parts := strings.Split(payload, "|")
	if len(parts) != 3 {
		return false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || s.now().Unix() >= exp {
		return false
	}
	return parts[0] == s.admin.User() && parts[2] == s.admin.Fingerprint()
}

// Require lets requests with a valid session through. Page loads without one
// are redirected to the login form (remembering where they were going);
// other requests get 401.
func (s *Sessions) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Valid(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			http.Redirect(w, r, loginPath+"?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		http.Error(w, "Sesión expirada: vuelve a ingresar", http.StatusUnauthorized)
	})
}

// SafeNext returns next if it is a dashboard path, else the dashboard home.
// It prevents the login form from redirecting to another site.
func SafeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/dashboard") || strings.HasPrefix(next, loginPath) {
		return "/dashboard"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/dashboard"
	}
	return next
}

func (s *Sessions) sign(payload string) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

func (s *Sessions) cookie(r *http.Request, value string, exp time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookie,
		Value:    value,
		Path:     cookiePath,
		Expires:  exp,
		HttpOnly: true,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		SameSite: http.SameSiteLaxMode,
	}
}

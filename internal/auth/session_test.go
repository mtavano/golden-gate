package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func newSessions(t *testing.T) (*Sessions, *Admin) {
	t.Helper()
	db := newDB(t)
	a, err := NewAdmin(db, "admin", "initial-pass", false, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSessions(db, a, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s, a
}

// login returns the cookie a successful Issue sets.
func login(t *testing.T, s *Sessions) *http.Cookie {
	t.Helper()
	rr := httptest.NewRecorder()
	s.Issue(rr, httptest.NewRequest(http.MethodPost, "/dashboard/login", nil))
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	return cookies[0]
}

func withCookie(c *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/dashboard/config", nil)
	if c != nil {
		r.AddCookie(c)
	}
	return r
}

func TestSessionCookieAttributes(t *testing.T) {
	s, _ := newSessions(t)
	c := login(t, s)
	if c.Name != SessionCookie || c.Path != "/dashboard" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected cookie: %+v", c)
	}
}

func TestSessionValidAcrossDashboardPages(t *testing.T) {
	s, _ := newSessions(t)
	c := login(t, s)
	for _, p := range []string{"/dashboard", "/dashboard/config", "/dashboard/account", "/dashboard/services/x"} {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		r.AddCookie(c)
		if !s.Valid(r) {
			t.Fatalf("session should be valid on %s", p)
		}
	}
}

func TestSessionRejectsTamperingAndExpiry(t *testing.T) {
	s, _ := newSessions(t)
	c := login(t, s)

	if s.Valid(withCookie(nil)) {
		t.Fatal("no cookie must be invalid")
	}
	tampered := *c
	tampered.Value = strings.Replace(c.Value, ".", "x.", 1)
	if s.Valid(withCookie(&tampered)) {
		t.Fatal("tampered cookie must be invalid")
	}

	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if s.Valid(withCookie(c)) {
		t.Fatal("expired cookie must be invalid")
	}
}

func TestPasswordChangeInvalidatesSessions(t *testing.T) {
	s, a := newSessions(t)
	c := login(t, s)
	if err := a.ChangePassword("initial-pass", "a-much-better-pass", "a-much-better-pass"); err != nil {
		t.Fatal(err)
	}
	if s.Valid(withCookie(c)) {
		t.Fatal("old session must die after a password change")
	}
	if !s.Valid(withCookie(login(t, s))) {
		t.Fatal("a session issued after the change must be valid")
	}
}

func TestSessionSecretSurvivesRestart(t *testing.T) {
	db := newDB(t)
	a, _ := NewAdmin(db, "admin", "initial-pass", false, zap.NewNop())
	s1, _ := NewSessions(db, a, time.Hour)
	c := login(t, s1)

	s2, err := NewSessions(db, a, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.Valid(withCookie(c)) {
		t.Fatal("sessions must survive a restart")
	}
}

func TestRequireRedirectsToLogin(t *testing.T) {
	s, _ := newSessions(t)
	h := s.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/dashboard/config?x=1", nil))
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/dashboard/login?next=%2Fdashboard%2Fconfig%3Fx%3D1" {
		t.Fatalf("GET: %d %q", rr.Code, rr.Header().Get("Location"))
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/dashboard/config", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("POST without session: %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, withCookie(login(t, s)))
	if rr.Code != http.StatusTeapot {
		t.Fatalf("with session: %d", rr.Code)
	}
}

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"":                        "/dashboard",
		"/dashboard/config":       "/dashboard/config",
		"/dashboard/services/a?x": "/dashboard/services/a?x",
		"https://evil.com":        "/dashboard",
		"//evil.com/dashboard":    "/dashboard",
		"/buda/markets":           "/dashboard",
		"/dashboard/login":        "/dashboard",
	}
	for in, want := range cases {
		if got := SafeNext(in); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

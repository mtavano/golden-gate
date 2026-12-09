package auth

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/migrations"
	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func newDB(t *testing.T) *storage.SqlStore {
	t.Helper()
	db, err := storage.NewSqlStore("sqlite", filepath.Join(t.TempDir(), "gg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	goose.SetBaseFS(migrations.EmbeddedFS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("sqlite"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(db.DB.DB, "."); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestEnvPasswordThenChangeFromPanel(t *testing.T) {
	db := newDB(t)
	a, err := NewAdmin(db, "admin", "initial-pass", false, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	if a.Source() != SourceEnv || !a.Check("admin", "initial-pass") {
		t.Fatal("env password should work first")
	}
	if a.Check("other", "initial-pass") {
		t.Fatal("wrong user must fail")
	}

	if err := a.ChangePassword("initial-pass", "a-much-better-pass", "a-much-better-pass"); err != nil {
		t.Fatal(err)
	}
	if a.Source() != SourcePanel {
		t.Fatalf("source = %s, want panel", a.Source())
	}
	if a.Check("admin", "initial-pass") {
		t.Fatal("old password must stop working")
	}
	// Twice: the second hit goes through the verified cache.
	for range 2 {
		if !a.Check("admin", "a-much-better-pass") {
			t.Fatal("new password must work")
		}
	}

	// A restart keeps the saved password and ignores EDITOR_PASS.
	b, err := NewAdmin(db, "admin", "initial-pass", false, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	if b.Source() != SourcePanel || !b.Check("admin", "a-much-better-pass") || b.Check("admin", "initial-pass") {
		t.Fatal("saved password must survive restarts and win over env")
	}

	// Reset falls back to EDITOR_PASS.
	c, err := NewAdmin(db, "admin", "initial-pass", true, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	if c.Source() != SourceEnv || !c.Check("admin", "initial-pass") {
		t.Fatal("reset must fall back to env password")
	}
}

func TestGeneratedPasswordIsLogged(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	a, err := NewAdmin(newDB(t), "admin", "", false, zap.New(core))
	if err != nil {
		t.Fatal(err)
	}
	if a.Source() != SourceGenerated {
		t.Fatalf("source = %s", a.Source())
	}
	if len(logs.All()) != 1 {
		t.Fatalf("expected one warning, got %d", len(logs.All()))
	}
	pass, _ := logs.All()[0].ContextMap()["password"].(string)
	if len(pass) != 20 || !a.Check("admin", pass) {
		t.Fatalf("logged password %q does not authenticate", pass)
	}
}

func TestChangePasswordValidation(t *testing.T) {
	a, err := NewAdmin(newDB(t), "admin", "initial-pass", false, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	long := string(make([]byte, 73))
	cases := []struct {
		name, current, next, confirm string
		want                         error
	}{
		{"wrong current", "nope", "a-much-better-pass", "a-much-better-pass", ErrWrongPassword},
		{"mismatch", "initial-pass", "a-much-better-pass", "a-much-better-pasz", ErrMismatch},
		{"too short", "initial-pass", "short", "short", ErrTooShort},
		{"too long", "initial-pass", long, long, ErrTooLong},
		{"same as current", "initial-pass", "initial-pass", "initial-pass", ErrSamePassword},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := a.ChangePassword(tc.current, tc.next, tc.confirm); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if a.Source() != SourceEnv || !a.Check("admin", "initial-pass") {
				t.Fatal("failed change must not alter the password")
			}
		})
	}
}

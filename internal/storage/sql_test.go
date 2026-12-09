package storage_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/storagetest"
)

func TestWithSearchPath(t *testing.T) {
	got, err := storage.WithSearchPath("postgres://u:p@host:5432/db?sslmode=require", "golden_gate")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(got)
	if u.Query().Get("search_path") != "golden_gate" || u.Query().Get("sslmode") != "require" {
		t.Fatalf("url dsn: %s", got)
	}

	got, _ = storage.WithSearchPath("host=h user=u dbname=db", "golden_gate")
	if !strings.HasSuffix(got, " search_path=golden_gate") {
		t.Fatalf("keyword dsn: %s", got)
	}
}

func TestOpenRejectsInvalidSchema(t *testing.T) {
	for _, s := range []string{"Golden", "gg;drop", "a-b", `x"y`} {
		if _, err := storage.Open("postgres://localhost/db", s, ""); err == nil || !strings.Contains(err.Error(), "invalid DB_SCHEMA") {
			t.Errorf("schema %q: err = %v", s, err)
		}
	}
}

// Reproduces the production failure: the database already belongs to another
// app that uses goose, with migrations up to 20260726120000. Sharing its
// schema makes goose abort ("missing migrations"); a dedicated schema works
// and leaves the other app untouched.
func TestOpenWithAnotherGooseAppInTheDatabase(t *testing.T) {
	base := storagetest.PostgresURL(t)
	otherApp := storagetest.RandomSchema()
	ours := storagetest.RandomSchema()

	admin, err := sqlx.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	// Cleanups run last-in first-out: drop the schemas, then close admin.
	t.Cleanup(func() { admin.Close() })
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP SCHEMA IF EXISTS " + otherApp + " CASCADE")
		_, _ = admin.Exec("DROP SCHEMA IF EXISTS " + ours + " CASCADE")
	})
	for _, stmt := range []string{
		"CREATE SCHEMA " + otherApp,
		"CREATE TABLE " + otherApp + ".goose_db_version (id serial PRIMARY KEY, version_id bigint NOT NULL, is_applied boolean NOT NULL, tstamp timestamp DEFAULT now())",
		"INSERT INTO " + otherApp + ".goose_db_version (version_id, is_applied) VALUES (0, true), (20260726120000, true)",
		"CREATE TABLE " + otherApp + ".settings (id int)", // same name as ours
	} {
		if _, err := admin.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// The other app's schema plays the role of "public" (the default).
	u, _ := url.Parse(base)
	q := u.Query()
	q.Set("search_path", otherApp)
	u.RawQuery = q.Encode()
	shared := u.String()

	t.Run("sharing the schema fails like in production", func(t *testing.T) {
		_, err := storage.Open(shared, "", "")
		if err == nil || !strings.Contains(err.Error(), "missing migrations") {
			t.Fatalf("expected goose missing-migrations error, got %v", err)
		}
	})

	t.Run("dedicated schema works", func(t *testing.T) {
		db, err := storage.Open(shared, ours, "")
		if err != nil {
			t.Fatalf("Open with own schema: %v", err)
		}
		defer db.Close()

		var n int
		if err := admin.Get(&n, "SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name IN ('request_logs','settings','goose_db_version')", ours); err != nil || n != 3 {
			t.Fatalf("our tables in %s: %d (%v)", ours, n, err)
		}
		var maxVersion int64
		if err := admin.Get(&maxVersion, "SELECT max(version_id) FROM "+otherApp+".goose_db_version"); err != nil || maxVersion != 20260726120000 {
			t.Fatalf("other app's goose table changed: max=%d err=%v", maxVersion, err)
		}
		if err := admin.Get(&n, "SELECT count(*) FROM information_schema.tables WHERE table_schema = $1", otherApp); err != nil || n != 2 {
			t.Fatalf("other app's schema changed: %d tables (%v)", n, err)
		}
	})
}

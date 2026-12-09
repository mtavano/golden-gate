// Package storagetest opens throwaway databases for tests: a SQLite file in
// a temp dir, and, when TEST_DATABASE_URL is set, an isolated schema in that
// Postgres database.
package storagetest

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/mtavano/golden-gate/internal/storage"
)

// SQLite returns a migrated SQLite database that is removed after the test.
func SQLite(t testing.TB) *storage.SqlStore {
	t.Helper()
	db, err := storage.Open("", filepath.Join(t.TempDir(), "gg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Postgres returns a migrated database in a fresh schema of
// TEST_DATABASE_URL, dropped after the test. It skips without the variable.
func Postgres(t testing.TB) *storage.SqlStore {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "gg_test_" + hex.EncodeToString(b)

	admin, err := sqlx.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA " + schema + " CASCADE") })

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema) // pgx passes unknown params as runtime params
	u.RawQuery = q.Encode()

	db, err := storage.Open(u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Each runs fn once per engine: SQLite always, Postgres when configured.
func Each(t *testing.T, fn func(t *testing.T, db *storage.SqlStore)) {
	t.Run("sqlite", func(t *testing.T) { fn(t, SQLite(t)) })
	t.Run("postgres", func(t *testing.T) { fn(t, Postgres(t)) })
}

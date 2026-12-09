// Package storagetest opens throwaway databases for tests: a SQLite file in
// a temp dir, and, when TEST_DATABASE_URL is set, an isolated schema in that
// Postgres database.
package storagetest

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/mtavano/golden-gate/internal/storage"
)

// SQLite returns a migrated SQLite database that is removed after the test.
func SQLite(t testing.TB) *storage.SqlStore {
	t.Helper()
	db, err := storage.Open("", "", filepath.Join(t.TempDir(), "gg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Postgres returns a migrated database in a fresh schema of
// TEST_DATABASE_URL, created by storage.Open itself (the production path) and
// dropped after the test. It skips without the variable.
func Postgres(t testing.TB) *storage.SqlStore {
	t.Helper()
	base := PostgresURL(t)
	schema := RandomSchema()

	t.Cleanup(func() {
		admin, err := sqlx.Open("pgx", base)
		if err != nil {
			return
		}
		defer admin.Close()
		_, _ = admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
	})

	db, err := storage.Open(base, schema, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// PostgresURL returns TEST_DATABASE_URL or skips the test.
func PostgresURL(t testing.TB) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	return base
}

// RandomSchema returns a unique, valid schema name for a test.
func RandomSchema() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "gg_test_" + hex.EncodeToString(b)
}

// Each runs fn once per engine: SQLite always, Postgres when configured.
func Each(t *testing.T, fn func(t *testing.T, db *storage.SqlStore)) {
	t.Run("sqlite", func(t *testing.T) { fn(t, SQLite(t)) })
	t.Run("postgres", func(t *testing.T) { fn(t, Postgres(t)) })
}

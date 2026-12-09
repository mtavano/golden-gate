package migrations

import (
	"database/sql"
	"embed"
	"fmt"

	"github.com/pressly/goose/v3"
)

// EmbeddedFS bundles the migrations package contents so goose has a base FS
// regardless of the runtime CWD. The actual migration logic is registered via
// goose.AddMigrationContext in each migration's init(); the embedded files
// are only used to satisfy goose's directory check.
//
//go:embed *.go
var EmbeddedFS embed.FS

// Dialects supported by the migrations.
const (
	SQLite   = "sqlite"
	Postgres = "postgres"
)

// dialect is the target of the current Run. Migrations read it to pick the
// right DDL; goose runs them sequentially, so a package variable is enough.
var dialect = SQLite

// Run applies every pending migration for the given dialect.
func Run(db *sql.DB, d string) error {
	if d != SQLite && d != Postgres {
		return fmt.Errorf("migrations: unsupported dialect %q", d)
	}
	dialect = d
	goose.SetBaseFS(EmbeddedFS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect(d); err != nil {
		return err
	}
	return goose.Up(db, ".")
}

// pick returns the statement for the active dialect.
func pick(sqlite, postgres string) string {
	if dialect == Postgres {
		return postgres
	}
	return sqlite
}

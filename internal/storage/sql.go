package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"github.com/jmoiron/sqlx"
	"github.com/mtavano/golden-gate/migrations"
	"github.com/pkg/errors"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Dialect identifies the database engine behind a SqlStore.
type Dialect string

const (
	SQLite   Dialect = migrations.SQLite
	Postgres Dialect = migrations.Postgres
)

// SqlStore is the database wrapper. Queries are written with "?"
// placeholders and rebound to the engine's syntax ($1, $2… on Postgres), so
// the same query code runs on SQLite and Postgres.
type SqlStore struct {
	*sqlx.DB
	dialect Dialect
	schema  string // Postgres schema holding every table, "" = server default
}

// DefaultSchema is the Postgres schema Golden Gate uses unless DB_SCHEMA says
// otherwise. A dedicated schema keeps its tables, and goose's version table,
// apart from any other application sharing the database.
const DefaultSchema = "golden_gate"

var schemaNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

var _ Database = &SqlStore{}

// Open connects to Postgres when databaseURL is set, otherwise to the SQLite
// file at sqlitePath, and applies pending migrations. On Postgres every table
// lives in schema (created if missing); an empty schema uses the server's
// default search_path.
func Open(databaseURL, schema, sqlitePath string) (*SqlStore, error) {
	var (
		st  *SqlStore
		err error
	)
	if databaseURL != "" {
		st, err = openPostgres(databaseURL, schema)
	} else {
		st, err = openSQLite(sqlitePath)
	}
	if err != nil {
		return nil, err
	}
	if err := migrations.Run(st.DB.DB, string(st.dialect)); err != nil {
		st.Close()
		return nil, errors.Wrap(err, "storage: migrations failed")
	}
	return st, nil
}

func openPostgres(rawURL, schema string) (*SqlStore, error) {
	dsn := rawURL
	if schema != "" {
		if !schemaNameRe.MatchString(schema) {
			return nil, fmt.Errorf("storage: invalid DB_SCHEMA %q (lowercase letters, digits and _)", schema)
		}
		var err error
		if dsn, err = withSearchPath(rawURL, schema); err != nil {
			return nil, err
		}
	}

	db, err := sqlx.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	// On Railway the database may still be starting when the gateway boots
	// (both deploy together), so retry for a while before giving up.
	var pingErr error
	for attempt := 0; attempt < 15; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		pingErr = db.PingContext(ctx)
		cancel()
		if pingErr == nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if pingErr != nil {
		db.Close()
		return nil, errors.Wrap(pingErr, "storage: cannot reach Postgres (DATABASE_URL)")
	}

	if schema != "" {
		// schema matched schemaNameRe, so it is safe to interpolate.
		if _, err := db.Exec(`CREATE SCHEMA IF NOT EXISTS "` + schema + `"`); err != nil {
			db.Close()
			return nil, errors.Wrapf(err, "storage: creating schema %q", schema)
		}
	}
	return &SqlStore{DB: db, dialect: Postgres, schema: schema}, nil
}

// withSearchPath makes every connection resolve unqualified names in schema
// only. It accepts URL DSNs (postgres://…) and key=value DSNs.
func withSearchPath(dsn, schema string) (string, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", errors.Wrap(err, "storage: parsing DATABASE_URL")
		}
		q := u.Query()
		q.Set("search_path", schema) // pgx sends unknown params as runtime params
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	return dsn + " search_path=" + schema, nil
}

func openSQLite(path string) (*SqlStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, errors.Wrap(err, "storage: creating data directory")
	}
	db, err := sqlx.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	// SQLite supports a single writer; force a serial pool so PRAGMAs apply
	// consistently and writers don't fight for the same file.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	for _, p := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, errors.Wrapf(err, "storage: failed to apply %q", p)
		}
	}
	return &SqlStore{DB: db, dialect: SQLite}, nil
}

// Dialect reports the engine in use.
func (st *SqlStore) Dialect() Dialect { return st.dialect }

// Describe is a human-readable name of where data lives, for the UI.
func (st *SqlStore) Describe() string {
	if st.dialect == Postgres {
		if st.schema != "" {
			return "PostgreSQL, schema " + st.schema
		}
		return "PostgreSQL"
	}
	return "SQLite"
}

func (st *SqlStore) Get(dest any, query string, args ...any) error {
	return st.DB.Get(dest, st.Rebind(query), args...)
}

func (st *SqlStore) Select(dest any, query string, args ...any) error {
	return st.DB.Select(dest, st.Rebind(query), args...)
}

func (st *SqlStore) Exec(query string, args ...any) (sql.Result, error) {
	return st.DB.Exec(st.Rebind(query), args...)
}

func (st *SqlStore) Query(query string, args ...any) (*sql.Rows, error) {
	return st.DB.Query(st.Rebind(query), args...)
}

func (st *SqlStore) BeginTx(ctx context.Context) (Transactioner, error) {
	tx, err := st.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, errors.Wrap(err, "storage: SqlStore.BeginTx error")
	}
	return &rebindTx{tx}, nil
}

// rebindTx applies the same placeholder rebinding inside transactions.
type rebindTx struct{ *sqlx.Tx }

func (t *rebindTx) Get(dest any, query string, args ...any) error {
	return t.Tx.Get(dest, t.Rebind(query), args...)
}

func (t *rebindTx) Select(dest any, query string, args ...any) error {
	return t.Tx.Select(dest, t.Rebind(query), args...)
}

func (t *rebindTx) Exec(query string, args ...any) (sql.Result, error) {
	return t.Tx.Exec(t.Rebind(query), args...)
}

func (t *rebindTx) Query(query string, args ...any) (*sql.Rows, error) {
	return t.Tx.Query(t.Rebind(query), args...)
}

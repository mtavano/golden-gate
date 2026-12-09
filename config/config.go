package config

import "time"

type Config struct {
	// Global
	Environment string `envconfig:"environment" default:"development"`
	// DatabaseURL selects Postgres (e.g. Railway's ${{Postgres.DATABASE_URL}}).
	// When empty, the SQLite file at DBPath is used.
	DatabaseURL string `envconfig:"database_url"`
	// DBSchema is the Postgres schema for every Golden Gate table, created
	// if missing, so a shared database never mixes with other apps. Set it
	// to "public" to use the default schema.
	DBSchema string `envconfig:"db_schema" default:"golden_gate"`
	DBPath   string `envconfig:"db_path" default:"./data/golden_gate.db"`
	// ConfigPath is only a seed: routes are read from it the first time the
	// database has none. After that they live in the database.
	ConfigPath   string `envconfig:"config_path" default:"./configs/service.json"`
	TimeZone     string `envconfig:"time_zone" default:"America/Santiago"`
	Port         int    `envconfig:"port" default:"8080"`
	MaxBodyBytes int    `envconfig:"max_body_bytes" default:"1048576"`

	// UpstreamTimeout caps how long we wait for the upstream's response
	// headers. It deliberately does not bound the body so streaming responses
	// (SSE, large downloads) keep working.
	UpstreamTimeout time.Duration `envconfig:"upstream_timeout" default:"30s"`

	// GatewayToken must be sent by callers in the X-Golden-Gate-Token header
	// to use any proxied route. Empty disables the proxy (fail closed).
	GatewayToken string `envconfig:"gateway_token"`

	// Dashboard login. EditorPass is only the initial password: once it
	// is changed from /dashboard/account the saved one wins. If both are
	// empty a random password is generated and printed in the boot log.
	EditorUser string `envconfig:"editor_user" default:"admin"`
	EditorPass string `envconfig:"editor_pass"`

	// SessionTTL is how long a dashboard login lasts.
	SessionTTL time.Duration `envconfig:"session_ttl" default:"168h"`

	// AdminPasswordReset deletes the password saved from the dashboard at
	// boot, falling back to EditorPass (or a generated one). Recovery only.
	AdminPasswordReset bool `envconfig:"admin_password_reset" default:"false"`
}

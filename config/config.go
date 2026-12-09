package config

import "time"

type Config struct {
	// Global
	Environment  string `envconfig:"environment" default:"development"`
	DBDriver     string `envconfig:"db_driver" default:"sqlite"`
	DBPath       string `envconfig:"db_path" default:"./data/golden_gate.db"`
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

	// Dashboard + editor basic-auth credentials. An empty password disables
	// the dashboard (fail closed) instead of shipping a well-known default.
	EditorUser string `envconfig:"editor_user" default:"admin"`
	EditorPass string `envconfig:"editor_pass"`
}

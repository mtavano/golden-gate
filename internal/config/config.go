package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
)

type ServiceConfig struct {
	BasePrefix string `json:"base_prefix"`
	Target     string `json:"target"`
}

type Config struct {
	Services map[string]ServiceConfig `json:"-"`
}

// ParseServices decodes a service.json document.
func ParseServices(data []byte) (map[string]ServiceConfig, error) {
	services := map[string]ServiceConfig{}
	if err := json.Unmarshal(data, &services); err != nil {
		return nil, err
	}
	return services, nil
}

// LoadSeed returns the routes used the first time the gateway starts with an
// empty database: the service.json at path if it exists, else the default
// embedded in the binary. It never writes files.
func LoadSeed(path string) (map[string]ServiceConfig, string, error) {
	data, source := DefaultServiceJSON, "embedded default"
	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			data, source = raw, path
		case !os.IsNotExist(err):
			return nil, "", err
		}
	}
	services, err := ParseServices(data)
	if err != nil {
		return nil, "", fmt.Errorf("config parse %s: %w", source, err)
	}
	if err := Validate(&Config{Services: services}); err != nil {
		return nil, "", fmt.Errorf("%s: %w", source, err)
	}
	return services, source, nil
}

// Validate rejects configurations that would conflict with the dashboard
// routes or contain malformed entries. It returns a multi-error string so
// every offending service is surfaced at once.
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("nil config")
	}

	var errs []string
	seenPrefix := make(map[string]string, len(cfg.Services))

	for name, sc := range cfg.Services {
		if name == "" {
			errs = append(errs, "service has empty name")
			continue
		}
		if sc.BasePrefix == "" {
			errs = append(errs, fmt.Sprintf("%s: base_prefix is empty", name))
		} else if !strings.HasPrefix(sc.BasePrefix, "/") {
			errs = append(errs, fmt.Sprintf("%s: base_prefix %q must start with /", name, sc.BasePrefix))
		} else if sc.BasePrefix == "/" {
			errs = append(errs, fmt.Sprintf("%s: base_prefix '/' would shadow the dashboard", name))
		} else if strings.HasPrefix(sc.BasePrefix, "/dashboard") {
			errs = append(errs, fmt.Sprintf("%s: base_prefix %q is reserved (collides with /dashboard)", name, sc.BasePrefix))
		} else if sc.BasePrefix == "/healthz" || strings.HasPrefix(sc.BasePrefix, "/healthz/") {
			errs = append(errs, fmt.Sprintf("%s: base_prefix %q is reserved (collides with /healthz)", name, sc.BasePrefix))
		} else if other, ok := seenPrefix[sc.BasePrefix]; ok {
			errs = append(errs, fmt.Sprintf("%s: base_prefix %q is already used by %s", name, sc.BasePrefix, other))
		} else {
			seenPrefix[sc.BasePrefix] = name
		}

		if sc.Target == "" {
			errs = append(errs, fmt.Sprintf("%s: target is empty", name))
		} else {
			u, err := url.Parse(sc.Target)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: target %q is not a valid URL: %v", name, sc.Target, err))
			} else if u.Scheme != "http" && u.Scheme != "https" {
				errs = append(errs, fmt.Sprintf("%s: target %q must use http or https", name, sc.Target))
			} else if u.Host == "" {
				errs = append(errs, fmt.Sprintf("%s: target %q has no host", name, sc.Target))
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid service config:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

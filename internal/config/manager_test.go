package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func newTestManager(t *testing.T, initial string) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "service.json")
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(path, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	return m, path
}

func readServices(t *testing.T, path string) map[string]ServiceConfig {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]ServiceConfig
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestManagerUpdateAppliesAndPersists(t *testing.T) {
	m, path := newTestManager(t, `{"a":{"base_prefix":"/a","target":"https://a.com"}}`)

	var notified *Config
	m.Subscribe(func(c *Config) { notified = c })

	err := m.Update(func(s map[string]ServiceConfig) error {
		s["b"] = ServiceConfig{BasePrefix: "/b", Target: "https://b.com"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(m.Current().Services) != 2 {
		t.Fatalf("live snapshot has %d services, want 2", len(m.Current().Services))
	}
	if notified == nil || len(notified.Services) != 2 {
		t.Fatal("subscriber not notified with the new config")
	}
	if got := readServices(t, path); got["b"].Target != "https://b.com" {
		t.Fatalf("file not persisted: %v", got)
	}
}

func TestManagerUpdateRejectsInvalidWithoutSideEffects(t *testing.T) {
	m, path := newTestManager(t, `{"a":{"base_prefix":"/a","target":"https://a.com"}}`)
	before, _ := os.ReadFile(path)

	cases := map[string]func(map[string]ServiceConfig) error{
		"duplicate prefix": func(s map[string]ServiceConfig) error {
			s["b"] = ServiceConfig{BasePrefix: "/a", Target: "https://b.com"}
			return nil
		},
		"reserved prefix": func(s map[string]ServiceConfig) error {
			s["b"] = ServiceConfig{BasePrefix: "/dashboard", Target: "https://b.com"}
			return nil
		},
		"callback error": func(map[string]ServiceConfig) error { return errors.New("nope") },
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			if err := m.Update(fn); err == nil {
				t.Fatal("expected error")
			}
			if len(m.Current().Services) != 1 {
				t.Fatal("live snapshot changed")
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(before) {
				t.Fatal("file changed")
			}
		})
	}
}

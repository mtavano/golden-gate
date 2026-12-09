package config

import "testing"

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestApplyPlatformDefaults(t *testing.T) {
	base := Config{DBPath: "./data/golden_gate.db", ConfigPath: "./configs/service.json"}

	t.Run("no volume keeps defaults", func(t *testing.T) {
		c := base
		if notes := c.ApplyPlatformDefaults(env(nil)); notes != nil || c.DBPath != base.DBPath {
			t.Fatalf("changed without a volume: %+v", c)
		}
	})

	t.Run("volume moves unset paths", func(t *testing.T) {
		c := base
		c.ApplyPlatformDefaults(env(map[string]string{"RAILWAY_VOLUME_MOUNT_PATH": "/data"}))
		if c.DBPath != "/data/golden_gate.db" || c.ConfigPath != "/data/service.json" {
			t.Fatalf("got %+v", c)
		}
	})

	t.Run("explicit paths win", func(t *testing.T) {
		c := base
		c.DBPath = "/custom/db"
		c.ApplyPlatformDefaults(env(map[string]string{"RAILWAY_VOLUME_MOUNT_PATH": "/data", "DB_PATH": "/custom/db"}))
		if c.DBPath != "/custom/db" || c.ConfigPath != "/data/service.json" {
			t.Fatalf("got %+v", c)
		}
	})
}

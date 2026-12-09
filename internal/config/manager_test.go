package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtavano/golden-gate/internal/config"
	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/storagetest"
	"go.uber.org/zap"
)

func writeSeed(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "service.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func newManager(t *testing.T, db *storage.SqlStore, seed string) *config.Manager {
	t.Helper()
	m, err := config.NewManager(config.NewDBStore(db, db.Describe()), seed, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManagerSeedsFromFileOnce(t *testing.T) {
	storagetest.Each(t, func(t *testing.T, db *storage.SqlStore) {
		seed := writeSeed(t, `{"a":{"base_prefix":"/a","target":"https://a.com"}}`)
		m := newManager(t, db, seed)
		if m.Current().Services["a"].Target != "https://a.com" {
			t.Fatalf("not seeded from file: %v", m.Current().Services)
		}

		// After the first boot the database wins: a changed seed is ignored.
		if err := os.WriteFile(seed, []byte(`{"z":{"base_prefix":"/z","target":"https://z.com"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		again := newManager(t, db, seed)
		if _, ok := again.Current().Services["a"]; !ok || len(again.Current().Services) != 1 {
			t.Fatalf("restart must read the database, got %v", again.Current().Services)
		}
	})
}

func TestManagerSeedsEmbeddedDefaultWithoutFile(t *testing.T) {
	m := newManager(t, storagetest.SQLite(t), filepath.Join(t.TempDir(), "missing.json"))
	if len(m.Current().Services) == 0 {
		t.Fatal("expected the embedded default routes")
	}
}

// The bug this fixes: routes created from the dashboard must survive a
// restart (a redeploy), because they live in the database.
func TestManagerUpdatePersistsAcrossRestart(t *testing.T) {
	storagetest.Each(t, func(t *testing.T, db *storage.SqlStore) {
		m := newManager(t, db, writeSeed(t, `{}`))

		var notified *config.Config
		m.Subscribe(func(c *config.Config) { notified = c })

		err := m.Update(func(s map[string]config.ServiceConfig) error {
			s["b"] = config.ServiceConfig{BasePrefix: "/b", Target: "https://b.com"}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if notified == nil || notified.Services["b"].Target != "https://b.com" {
			t.Fatal("subscriber not notified with the new routes")
		}

		restarted := newManager(t, db, "")
		if restarted.Current().Services["b"].Target != "https://b.com" {
			t.Fatalf("route lost after restart: %v", restarted.Current().Services)
		}
	})
}

func TestManagerUpdateRejectsInvalidWithoutSideEffects(t *testing.T) {
	db := storagetest.SQLite(t)
	m := newManager(t, db, writeSeed(t, `{"a":{"base_prefix":"/a","target":"https://a.com"}}`))

	cases := map[string]func(map[string]config.ServiceConfig) error{
		"duplicate prefix": func(s map[string]config.ServiceConfig) error {
			s["b"] = config.ServiceConfig{BasePrefix: "/a", Target: "https://b.com"}
			return nil
		},
		"reserved prefix": func(s map[string]config.ServiceConfig) error {
			s["b"] = config.ServiceConfig{BasePrefix: "/dashboard", Target: "https://b.com"}
			return nil
		},
		"callback error": func(map[string]config.ServiceConfig) error { return errors.New("nope") },
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			if err := m.Update(fn); err == nil {
				t.Fatal("expected error")
			}
			if len(m.Current().Services) != 1 {
				t.Fatal("live snapshot changed")
			}
			if len(newManager(t, db, "").Current().Services) != 1 {
				t.Fatal("database changed")
			}
		})
	}
}

// Two replicas share the database: a change saved by one reaches the other
// on its next refresh.
func TestManagerRefreshPicksUpOtherReplicaChanges(t *testing.T) {
	storagetest.Each(t, func(t *testing.T, db *storage.SqlStore) {
		a := newManager(t, db, writeSeed(t, `{}`))
		b := newManager(t, db, "")

		var routed int
		b.Subscribe(func(c *config.Config) { routed = len(c.Services) })

		if err := a.Update(func(s map[string]config.ServiceConfig) error {
			s["x"] = config.ServiceConfig{BasePrefix: "/x", Target: "https://x.com"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		config.Refresh(b)
		if routed != 1 || b.Current().Services["x"].Target != "https://x.com" {
			t.Fatalf("replica b did not pick up the change: %v", b.Current().Services)
		}
	})
}

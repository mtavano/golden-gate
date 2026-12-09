package config

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// DefaultPollInterval is how often Watch re-reads the store to pick up
// changes saved by other replicas.
const DefaultPollInterval = 10 * time.Second

// Manager owns the live route configuration. Routes are persisted in a Store
// (the database) and a validated snapshot is kept in memory for the proxy.
// Subscribers are notified after every change.
type Manager struct {
	store  Store
	logger *zap.Logger

	current atomic.Pointer[Config]

	mu          sync.Mutex
	subscribers []func(*Config)

	// writeMu serializes every snapshot change (dashboard saves and polls)
	// so subscribers always see changes in order.
	writeMu sync.Mutex
}

// NewManager loads the routes from store. On an empty store (first boot) it
// seeds them from the service.json at seedPath, or the embedded default,
// and saves them so every later boot reads from the store.
func NewManager(store Store, seedPath string, logger *zap.Logger) (*Manager, error) {
	services, found, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("loading routes: %w", err)
	}
	if !found {
		seed, source, err := LoadSeed(seedPath)
		if err != nil {
			return nil, fmt.Errorf("seeding routes: %w", err)
		}
		if err := store.Save(seed); err != nil {
			return nil, fmt.Errorf("saving seeded routes: %w", err)
		}
		logger.Info("routes seeded into the database", zap.String("source", source), zap.Int("services", len(seed)))
		services = seed
	}

	cfg := &Config{Services: services}
	if err := Validate(cfg); err != nil {
		return nil, fmt.Errorf("stored routes are invalid: %w", err)
	}

	m := &Manager{store: store, logger: logger}
	m.current.Store(cfg)
	return m, nil
}

// Current returns the latest validated snapshot. It is safe for concurrent
// reads with zero contention (atomic load).
func (m *Manager) Current() *Config {
	return m.current.Load()
}

// Location names where routes are stored, for the UI.
func (m *Manager) Location() string { return m.store.Describe() }

// Subscribe registers a callback invoked after every change. The callback
// must not block long. It fires once immediately with the current snapshot.
func (m *Manager) Subscribe(fn func(*Config)) {
	m.mu.Lock()
	m.subscribers = append(m.subscribers, fn)
	m.mu.Unlock()
	fn(m.Current())
}

// Update applies fn to a copy of the current routes, validates the result,
// saves it to the store and makes it live immediately. If any step fails
// nothing changes. Concurrent calls are serialized, so read-modify-write
// edits from the dashboard never lose each other's changes.
func (m *Manager) Update(fn func(services map[string]ServiceConfig) error) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	next := maps.Clone(m.Current().Services)
	if next == nil {
		next = map[string]ServiceConfig{}
	}
	if err := fn(next); err != nil {
		return err
	}

	cfg := &Config{Services: next}
	if err := Validate(cfg); err != nil {
		return err
	}
	if err := m.store.Save(next); err != nil {
		return fmt.Errorf("saving routes: %w", err)
	}

	m.apply(cfg)
	return nil
}

// Watch re-reads the store every interval until ctx is cancelled, applying
// changes saved by another replica. Within one instance, Update already
// applies changes immediately.
func (m *Manager) Watch(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.refresh()
		}
	}
}

// refresh applies the stored routes if they differ from the live snapshot.
func (m *Manager) refresh() {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	services, found, err := m.store.Load()
	if err != nil || !found {
		if err != nil {
			m.logger.Warn("routes refresh failed; keeping current snapshot", zap.Error(err))
		}
		return
	}
	if sameServices(services, m.Current().Services) {
		return
	}
	cfg := &Config{Services: services}
	if err := Validate(cfg); err != nil {
		m.logger.Error("stored routes are invalid; keeping current snapshot", zap.Error(err))
		return
	}
	m.apply(cfg)
}

// apply swaps the snapshot and notifies subscribers. Callers hold writeMu.
func (m *Manager) apply(cfg *Config) {
	old := m.current.Swap(cfg)
	m.logger.Info("routes applied",
		zap.Int("previous_services", countServices(old)),
		zap.Int("new_services", len(cfg.Services)),
	)

	m.mu.Lock()
	subs := append([]func(*Config){}, m.subscribers...)
	m.mu.Unlock()
	for _, fn := range subs {
		fn(cfg)
	}
}

func sameServices(a, b map[string]ServiceConfig) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func countServices(c *Config) int {
	if c == nil {
		return 0
	}
	return len(c.Services)
}

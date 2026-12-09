package config

import (
	"encoding/json"

	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/query"
)

// servicesSettingKey is the settings row that holds the routes as JSON.
const servicesSettingKey = "services"

// Store persists the routes.
type Store interface {
	// Load returns the saved routes and whether any were saved yet.
	Load() (map[string]ServiceConfig, bool, error)
	Save(map[string]ServiceConfig) error
	// Describe names where routes live, for the UI.
	Describe() string
}

// DBStore keeps the routes in the settings table, so they live in the same
// database as everything else and survive redeploys.
type DBStore struct {
	db   storage.Database
	name string
}

// NewDBStore returns a Store backed by db; name is shown in the UI.
func NewDBStore(db storage.Database, name string) *DBStore {
	return &DBStore{db: db, name: name}
}

func (s *DBStore) Load() (map[string]ServiceConfig, bool, error) {
	raw, ok, err := query.GetSetting(s.db, servicesSettingKey)
	if err != nil || !ok {
		return nil, ok, err
	}
	services, err := ParseServices([]byte(raw))
	if err != nil {
		return nil, true, err
	}
	return services, true, nil
}

func (s *DBStore) Save(services map[string]ServiceConfig) error {
	data, err := json.Marshal(services)
	if err != nil {
		return err
	}
	return query.SetSetting(s.db, servicesSettingKey, string(data))
}

func (s *DBStore) Describe() string { return s.name }

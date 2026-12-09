package query

import (
	"database/sql"
	"errors"

	"github.com/mtavano/golden-gate/internal/storage"
)

// GetSetting returns the value stored under key and whether it exists.
func GetSetting(db storage.Transaction, key string) (string, bool, error) {
	var v string
	err := db.Get(&v, "SELECT value FROM settings WHERE key = ?", key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetSetting inserts or replaces the value stored under key.
func SetSetting(db storage.Transaction, key, value string) error {
	_, err := db.Exec(`
		INSERT INTO settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value)
	return err
}

// DeleteSetting removes key. Deleting a missing key is not an error.
func DeleteSetting(db storage.Transaction, key string) error {
	_, err := db.Exec("DELETE FROM settings WHERE key = ?", key)
	return err
}

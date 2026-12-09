// Package auth holds the dashboard admin credentials.
//
// The password comes from, in order of precedence:
//  1. a bcrypt hash saved from the dashboard (persisted in the settings table),
//  2. the EDITOR_PASS environment variable,
//  3. a random password generated at boot and printed in the log.
//
// Changing the password from the dashboard always wins, so the bootstrap value
// (env or generated) only matters until the first change.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math/big"
	"sync"
	"unicode/utf8"

	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/query"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

const (
	settingKey = "admin_password_bcrypt"
	// MinPasswordLength is the shortest password accepted from the dashboard.
	MinPasswordLength = 12
	// bcrypt ignores input past 72 bytes; refuse it instead of truncating.
	maxPasswordBytes = 72
)

// Source says where the active password comes from.
type Source string

const (
	SourcePanel     Source = "panel"     // changed from the dashboard
	SourceEnv       Source = "env"       // EDITOR_PASS
	SourceGenerated Source = "generated" // random, printed in the boot log
)

var (
	ErrWrongPassword = errors.New("la clave actual no es correcta")
	ErrTooShort      = errors.New("la clave nueva debe tener al menos 12 caracteres")
	ErrTooLong       = errors.New("la clave nueva no puede superar 72 bytes")
	ErrMismatch      = errors.New("la confirmación no coincide con la clave nueva")
	ErrSamePassword  = errors.New("la clave nueva debe ser distinta de la actual")
)

// Admin verifies dashboard credentials and lets the admin change the password.
type Admin struct {
	user string
	db   storage.Database

	mu       sync.RWMutex
	source   Source
	hash     []byte   // bcrypt hash when source == SourcePanel
	plain    [32]byte // sha256 of the bootstrap password otherwise
	verified [32]byte // sha256 of the last password that passed bcrypt
	cached   bool
}

// NewAdmin loads the saved password, or falls back to envPass, or generates
// one. With reset, a saved password is deleted first (recovery path for a
// forgotten password).
func NewAdmin(db storage.Database, user, envPass string, reset bool, logger *zap.Logger) (*Admin, error) {
	if user == "" {
		user = "admin"
	}
	a := &Admin{user: user, db: db}

	if reset {
		if err := query.DeleteSetting(db, settingKey); err != nil {
			return nil, err
		}
		logger.Warn("ADMIN_PASSWORD_RESET: saved dashboard password deleted; remove the variable after logging in")
	}

	hash, ok, err := query.GetSetting(db, settingKey)
	if err != nil {
		return nil, err
	}
	switch {
	case ok:
		a.source, a.hash = SourcePanel, []byte(hash)
	case envPass != "":
		a.source, a.plain = SourceEnv, sha256.Sum256([]byte(envPass))
	default:
		pass, err := randomPassword(20)
		if err != nil {
			return nil, err
		}
		a.source, a.plain = SourceGenerated, sha256.Sum256([]byte(pass))
		logger.Warn("dashboard password generated for this boot; change it from /dashboard/account",
			zap.String("user", user),
			zap.String("password", pass),
		)
	}
	return a, nil
}

// User returns the admin username.
func (a *Admin) User() string { return a.user }

// Source reports where the active password comes from.
func (a *Admin) Source() Source {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.source
}

// Fingerprint identifies the active password without revealing it. Session
// cookies embed it, so changing the password invalidates them.
func (a *Admin) Fingerprint() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	h := sha256.New()
	h.Write([]byte(a.source))
	h.Write(a.hash)
	h.Write(a.plain[:])
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Check reports whether user/pass are the admin credentials. The last
// bcrypt-verified password is remembered (as a sha256) so repeated checks
// don't pay bcrypt's cost each time.
func (a *Admin) Check(user, pass string) bool {
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(a.user)) == 1
	sum := sha256.Sum256([]byte(pass))

	a.mu.RLock()
	source, hash, plain, verified, cached := a.source, a.hash, a.plain, a.verified, a.cached
	a.mu.RUnlock()

	if source != SourcePanel {
		return userOK && subtle.ConstantTimeCompare(sum[:], plain[:]) == 1
	}
	if cached && subtle.ConstantTimeCompare(sum[:], verified[:]) == 1 {
		return userOK
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(pass)) != nil {
		return false
	}

	a.mu.Lock()
	if string(a.hash) == string(hash) { // still the same password
		a.verified, a.cached = sum, true
	}
	a.mu.Unlock()
	return userOK
}

// ChangePassword replaces the password after checking the current one. The
// new hash is persisted before it takes effect.
func (a *Admin) ChangePassword(current, next, confirm string) error {
	if !a.Check(a.user, current) {
		return ErrWrongPassword
	}
	switch {
	case next != confirm:
		return ErrMismatch
	case utf8.RuneCountInString(next) < MinPasswordLength:
		return ErrTooShort
	case len(next) > maxPasswordBytes:
		return ErrTooLong
	case next == current:
		return ErrSamePassword
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := query.SetSetting(a.db, settingKey, string(hash)); err != nil {
		return err
	}

	a.mu.Lock()
	a.source, a.hash, a.plain, a.cached = SourcePanel, hash, [32]byte{}, false
	a.mu.Unlock()
	return nil
}

const passwordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randomPassword(n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range out {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = passwordAlphabet[k.Int64()]
	}
	return string(out), nil
}

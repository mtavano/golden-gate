package config

// Refresh exposes the poll step to external tests.
func Refresh(m *Manager) { m.refresh() }

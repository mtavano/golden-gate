package config

import "path/filepath"

// ApplyPlatformDefaults adapts paths to the hosting platform. On Railway,
// when a volume is attached (RAILWAY_VOLUME_MOUNT_PATH) and DB_PATH /
// CONFIG_PATH were not set explicitly, both files are placed on the volume so
// data survives redeploys without extra configuration. lookup is
// os.LookupEnv in production. It returns human-readable notes for the log.
func (c *Config) ApplyPlatformDefaults(lookup func(string) (string, bool)) []string {
	mount, ok := lookup("RAILWAY_VOLUME_MOUNT_PATH")
	if !ok || mount == "" {
		return nil
	}

	var notes []string
	if _, set := lookup("DB_PATH"); !set {
		c.DBPath = filepath.Join(mount, "golden_gate.db")
		notes = append(notes, "DB_PATH defaulted to the Railway volume: "+c.DBPath)
	}
	if _, set := lookup("CONFIG_PATH"); !set {
		c.ConfigPath = filepath.Join(mount, "service.json")
		notes = append(notes, "CONFIG_PATH defaulted to the Railway volume: "+c.ConfigPath)
	}
	return notes
}

// OnRailway reports whether the process runs on Railway.
func OnRailway(lookup func(string) (string, bool)) bool {
	_, ok := lookup("RAILWAY_ENVIRONMENT_NAME")
	return ok
}

// EphemeralStorageWarning returns a message when data would be lost on the
// next deploy: running on Railway with SQLite and no volume. Empty otherwise.
func (c *Config) EphemeralStorageWarning(lookup func(string) (string, bool)) string {
	if c.DatabaseURL != "" || !OnRailway(lookup) {
		return ""
	}
	if mount, ok := lookup("RAILWAY_VOLUME_MOUNT_PATH"); ok && mount != "" {
		return ""
	}
	return "Almacenamiento efímero: rutas, clave e historial se borran en cada deploy. Agrega Postgres en Railway y define DATABASE_URL=${{Postgres.DATABASE_URL}}."
}

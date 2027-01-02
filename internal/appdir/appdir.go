// Package appdir resolves jokod's per-user state directory and file paths.
package appdir

import (
	"os"
	"path/filepath"
)

// Dir returns ~/.jokod.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".jokod"), nil
}

// ConfigFile returns ~/.jokod/config.json.
func ConfigFile() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// DBFile returns ~/.jokod/jokod.db.
func DBFile() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "jokod.db"), nil
}

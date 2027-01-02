package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/josuebrunel/jokod/internal/appdir"
	"github.com/josuebrunel/jokod/internal/domain"

	"github.com/josuebrunel/jokod/internal/trace"
)

type logSettings struct {
	enabled bool
	dest    string
}

func envTruthy(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// resolveLogSettings determines whether debug logging is enabled and where it
// should go. CLI flags win over env vars, which win over config.json.
func resolveLogSettings(opts cliOptions, cfg *domain.RuntimeConfig) logSettings {
	enabled := opts.debug || envTruthy("JOKOD_DEBUG")
	if cfg != nil && cfg.Debug {
		enabled = true
	}
	dest := strings.TrimSpace(opts.logFile)
	if dest == "" {
		dest = strings.TrimSpace(os.Getenv("JOKOD_LOG_FILE"))
	}
	if dest == "" {
		dest = strings.TrimSpace(os.Getenv("JOKOD_LOG"))
	}
	if dest == "" && cfg != nil {
		dest = strings.TrimSpace(cfg.LogFile)
	}
	if strings.EqualFold(dest, "off") {
		return logSettings{enabled: false}
	}
	if dest != "" {
		enabled = true
	}
	return logSettings{enabled: enabled, dest: dest}
}

func expandHomePath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// openTraceLogger opens the configured debug log destination. Headless runs
// default to stderr; TUI runs default to ~/.jokod/jokod.log so logs never
// corrupt the screen.
func openTraceLogger(mode string, opts cliOptions, cfg *domain.RuntimeConfig, stderr io.Writer, secret string) (*trace.Logger, func(), logSettings, error) {
	settings := resolveLogSettings(opts, cfg)
	closeFn := func() {}
	if !settings.enabled {
		return nil, closeFn, settings, nil
	}
	var w io.Writer
	switch {
	case strings.EqualFold(settings.dest, "stderr") || (settings.dest == "" && mode == "headless"):
		w = stderr
		if w == nil {
			w = os.Stderr
		}
	default:
		path := settings.dest
		if path == "" {
			dir, err := appdir.Dir()
			if err != nil {
				return nil, closeFn, settings, err
			}
			path = filepath.Join(dir, "jokod.log")
		}
		path = expandHomePath(path)
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, closeFn, settings, err
			}
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, closeFn, settings, err
		}
		w = f
		closeFn = func() { _ = f.Close() }
	}
	var secrets []string
	if secret != "" {
		secrets = append(secrets, secret)
	}
	return trace.New(w, secrets, trace.DefaultMaxLen), closeFn, settings, nil
}

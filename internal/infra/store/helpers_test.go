package store

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PROVIDER", "MODEL", "VARIANT", "EFFORT", "JOKOD_BASE_URL", "OPENAI_BASE_URL",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"DEEPSEEK_API_KEY", "OPENCODE_API_KEY", "NVIDIA_API_KEY",
		"JOKOD_DEBUG", "JOKOD_LOG", "JOKOD_LOG_FILE",
		"JOKOD_REQUEST_TIMEOUT", "JOKOD_TURN_TIMEOUT", "JOKOD_BASH_TIMEOUT", "JOKOD_MAX_RETRIES",
		"CONTEXT", "JOKOD_OUTPUT_LIMIT", "JOKOD_TOKEN_BUDGET", "JOKOD_COST_BUDGET",
		"JOKOD_COMPACTION_THRESHOLD", "JOKOD_MAX_TURNS",
	} {
		t.Setenv(key, "")
	}
}

func readConfigJSON(t *testing.T, path string) domain.Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg domain.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return cfg
}

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

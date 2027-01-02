package cli

import (
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestConfigDangerousBashSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-guard")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.DangerousBashAction != domain.BashGuardAsk || len(rc.DangerousBashPatterns) != 0 {
		t.Errorf("default guard config = %q %v", rc.DangerousBashAction, rc.DangerousBashPatterns)
	}

	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.DangerousBashAction = "deny"
		cfg.DangerousBashPatterns = []string{`kubectl\s+delete`, `terraform\s+destroy`}
	})
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig custom: %v", err)
	}
	if rc.DangerousBashAction != "deny" || len(rc.DangerousBashPatterns) != 2 {
		t.Errorf("custom guard config = %q %v", rc.DangerousBashAction, rc.DangerousBashPatterns)
	}

	// prepareRuntime wires the configured guard into the agent.
	dir := t.TempDir()
	t.Chdir(dir)
	agent, root, _, err := prepareRuntime(store, domain.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime: %v", err)
	}
	defer root.Close()
	if agent.BashGuard == nil || agent.BashGuard.Action != domain.BashGuardDeny {
		t.Fatalf("agent guard = %+v", agent.BashGuard)
	}
	if _, matched := agent.BashGuard.Match("terraform destroy"); !matched {
		t.Error("configured pattern did not match")
	}

	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.DangerousBashAction = "bogus"
	})
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "dangerous_bash_action") {
		t.Errorf("invalid action err = %v", err)
	}
	store.UpdateConfig(func(cfg *domain.Config) {
		cfg.DangerousBashAction = "ask"
		cfg.DangerousBashPatterns = []string{"["}
	})
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "dangerous_bash_pattern") {
		t.Errorf("invalid pattern err = %v", err)
	}
}

package store

import "testing"

func TestPermissionRulesPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if got := store.PermissionRule("bash", "ls"); got != "ask" {
		t.Fatalf("default bash permission = %q, want ask", got)
	}
	if err := store.SetPermissionRule("bash", "ls", "allow"); err != nil {
		t.Fatalf("SetPermissionRule: %v", err)
	}
	if got := store.PermissionRule("bash", "ls"); got != "allow" {
		t.Errorf("bash ls permission = %q, want allow", got)
	}
	if got := store.PermissionRule("bash", "rm -rf /"); got != "ask" {
		t.Errorf("other bash command permission = %q, want ask", got)
	}
	if err := store.SetPermissionRule("write", "", "deny"); err != nil {
		t.Fatalf("SetPermissionRule tool deny: %v", err)
	}
	if got := store.PermissionRule("write", "any.txt"); got != "deny" {
		t.Errorf("write permission = %q, want deny", got)
	}
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Permissions["bash:ls"] != "allow" || cfg.Permissions["write"] != "deny" {
		t.Errorf("config permissions = %+v", cfg.Permissions)
	}
	if err := store.SetPermissionRule("bash", "", "allow"); err != nil {
		t.Fatalf("tool allow: %v", err)
	}
	if got := store.PermissionRule("bash", "anything"); got != "allow" {
		t.Errorf("tool-level allow = %q, want allow", got)
	}
	if err := store.SetPermissionRule("bash", "ls", "ask"); err != nil {
		t.Fatalf("exact ask override: %v", err)
	}
	if got := store.PermissionRule("bash", "ls"); got != "ask" {
		t.Errorf("explicit ask override = %q, want ask", got)
	}
	if got := store.PermissionRule("bash", "anything"); got != "allow" {
		t.Errorf("other bash command = %q, want tool allow", got)
	}
	if err := store.SetPermissionRule("write", "", "bogus"); err == nil {
		t.Error("expected invalid permission action error")
	}
}

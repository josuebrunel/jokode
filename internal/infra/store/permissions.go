package store

import (
	"fmt"
	"strings"

	"github.com/josuebrunel/jokod/internal/permissions"
)

// PermissionRule returns the configured action (allow, ask or deny) for a tool
// call target.
func (s *SessionStore) PermissionRule(tool, target string) string {
	if action, ok := s.LookupPermissionRule(tool, target); ok {
		return action
	}
	return permissions.Ask
}

// LookupPermissionRule reports whether an explicit rule exists for a target.
func (s *SessionStore) LookupPermissionRule(tool, target string) (string, bool) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfg == nil {
		return "", false
	}
	return permissions.Lookup(s.cfg.Permissions, tool, target)
}

// PermissionRules returns a copy of all configured permission rules.
func (s *SessionStore) PermissionRules() map[string]string {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	out := make(map[string]string)
	if s.cfg == nil {
		return out
	}
	for k, v := range s.cfg.Permissions {
		out[k] = v
	}
	return out
}

// SetPermissionRule saves a permission rule, including explicit ask overrides.
func (s *SessionStore) SetPermissionRule(tool, target, action string) error {
	tool = strings.ToLower(strings.TrimSpace(tool))
	if tool == "" {
		return fmt.Errorf("permission requires a tool")
	}
	rawAction := action
	action = permissions.NormalizeAction(action)
	if action == "" {
		return fmt.Errorf("invalid permission action: %s", rawAction)
	}
	key := permissions.Key(tool, target)
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	prev := make(map[string]string, len(s.cfg.Permissions))
	for k, v := range s.cfg.Permissions {
		prev[k] = v
	}
	next := make(map[string]string, len(s.cfg.Permissions)+1)
	for k, v := range s.cfg.Permissions {
		next[k] = v
	}
	next[key] = action
	s.cfg.Permissions = next
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Permissions = prev
		return err
	}
	return nil
}

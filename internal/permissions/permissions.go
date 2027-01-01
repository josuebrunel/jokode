// Package permissions defines the tool permission domain values and rule
// lookup precedence used by jokod.
package permissions

import "strings"

const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
)

// NormalizeAction maps user-facing action strings to allow, ask or deny.
func NormalizeAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case Allow, "always", "yes", "true":
		return Allow
	case Deny, "no", "false", "block", "never":
		return Deny
	case Ask, "":
		return Ask
	default:
		return ""
	}
}

// Key builds the canonical rule key for a tool and optional target.
func Key(tool, target string) string {
	tool = strings.ToLower(strings.TrimSpace(tool))
	target = strings.TrimSpace(target)
	if target == "" {
		return tool
	}
	return tool + ":" + target
}

// SplitKey splits a canonical or user-provided rule key.
func SplitKey(key string) (tool, target string) {
	tool, target, _ = strings.Cut(key, ":")
	return strings.ToLower(strings.TrimSpace(tool)), strings.TrimSpace(target)
}

// ParseRuleFlag validates a CLI permission argument such as "bash" or
// "bash:git status".
func ParseRuleFlag(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errEmptyTool
	}
	tool, target := SplitKey(raw)
	if tool == "" {
		return "", errEmptyTool
	}
	return Key(tool, target), nil
}

type permissionError string

func (e permissionError) Error() string { return string(e) }

const errEmptyTool = permissionError("permission requires a tool")

// NormalizeMap rewrites a rule map to canonical keys and actions in place.
// It reports whether anything changed.
func NormalizeMap(rules map[string]string) bool {
	changed := false
	next := make(map[string]string, len(rules))
	for key, val := range rules {
		tool, target := SplitKey(key)
		if tool == "" {
			changed = true
			continue
		}
		action := NormalizeAction(val)
		if action == "" {
			action = Ask
		}
		nk := Key(tool, target)
		if nk != key || action != val {
			changed = true
		}
		next[nk] = action
	}
	if len(next) != len(rules) {
		changed = true
	}
	if changed {
		clear(rules)
		for k, v := range next {
			rules[k] = v
		}
	}
	return changed
}

// Lookup resolves a rule by precedence: exact tool:target, tool, then "*".
func Lookup(rules map[string]string, tool, target string) (string, bool) {
	if len(rules) == 0 {
		return "", false
	}
	tool = strings.ToLower(strings.TrimSpace(tool))
	if tool == "" {
		return "", false
	}
	keys := []string{Key(tool, target), tool, "*"}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		val, ok := rules[key]
		if !ok {
			continue
		}
		action := NormalizeAction(val)
		if action == "" {
			action = Ask
		}
		return action, true
	}
	return "", false
}

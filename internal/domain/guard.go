package domain

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	BashGuardAsk  = "ask"
	BashGuardDeny = "deny"
	BashGuardOff  = "off"
)

// defaultDangerousBashPatterns are matched case-insensitively against bash
// commands. They are a best-effort safety net, not a sandbox.
var defaultDangerousBashPatterns = []string{
	`(^|[;&|]\s*|\bsudo\s+)rm\s+(-{1,2}[a-zA-Z-]+\s+)*(-[a-zA-Z]*[rf][a-zA-Z]*|--recursive|--force)\b`,
	`\bgit\s+push\b[^\n]*(--force\b|--force-with-lease\b|\s-f\b)`,
	`\bgit\s+reset\s+--hard\b`,
	`\bgit\s+clean\s+(-[a-zA-Z]*f[a-zA-Z]*|--force)\b`,
	`\b(dd\s+if=|mkfs(\.\w+)?\b)`,
	`\bchmod\s+(-R\s+)?777\b`,
	`\b(curl|wget)\b[^|\n]*\|\s*(sh|bash)\b`,
}

// BashGuard matches high-risk shell command patterns and carries the
// configured action (ask, deny or off).
type BashGuard struct {
	Action   string
	patterns []*regexp.Regexp
}

// DefaultBashGuard asks before commands matching the built-in patterns.
var DefaultBashGuard = MustNewBashGuard(BashGuardAsk, defaultDangerousBashPatterns)

func MustNewBashGuard(action string, patterns []string) *BashGuard {
	g, err := NewBashGuard(action, patterns)
	if err != nil {
		panic(err)
	}
	return g
}

func NewBashGuard(action string, patterns []string) (*BashGuard, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = BashGuardAsk
	}
	if action != BashGuardAsk && action != BashGuardDeny && action != BashGuardOff {
		return nil, fmt.Errorf("invalid dangerous_bash_action %q: use ask, deny, or off", action)
	}
	if action == BashGuardOff {
		return &BashGuard{Action: action}, nil
	}
	source := patterns
	if len(source) == 0 {
		source = defaultDangerousBashPatterns
	}
	compiled := make([]*regexp.Regexp, 0, len(source))
	for _, raw := range source {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + raw)
		if err != nil {
			return nil, fmt.Errorf("invalid dangerous_bash_pattern %q: %w", raw, err)
		}
		compiled = append(compiled, re)
	}
	return &BashGuard{Action: action, patterns: compiled}, nil
}

// Match reports whether command matches any configured dangerous pattern.
func (g *BashGuard) Match(command string) (string, bool) {
	if g == nil || g.Action == BashGuardOff {
		return "", false
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", false
	}
	for _, re := range g.patterns {
		if re.MatchString(command) {
			return re.String(), true
		}
	}
	return "", false
}

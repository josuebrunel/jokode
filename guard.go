package main

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	bashGuardAsk  = "ask"
	bashGuardDeny = "deny"
	bashGuardOff  = "off"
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

type bashGuard struct {
	action   string
	patterns []*regexp.Regexp
}

var defaultBashGuard = mustNewBashGuard(bashGuardAsk, defaultDangerousBashPatterns)

func mustNewBashGuard(action string, patterns []string) *bashGuard {
	g, err := newBashGuard(action, patterns)
	if err != nil {
		panic(err)
	}
	return g
}

func newBashGuard(action string, patterns []string) (*bashGuard, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = bashGuardAsk
	}
	if action != bashGuardAsk && action != bashGuardDeny && action != bashGuardOff {
		return nil, fmt.Errorf("invalid dangerous_bash_action %q: use ask, deny, or off", action)
	}
	if action == bashGuardOff {
		return &bashGuard{action: action}, nil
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
	return &bashGuard{action: action, patterns: compiled}, nil
}

// match reports whether command matches any configured dangerous pattern.
func (g *bashGuard) match(command string) (string, bool) {
	if g == nil || g.action == bashGuardOff {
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

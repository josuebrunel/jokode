package ui

import "testing"

func TestCommandMatches(t *testing.T) {
	cases := []struct {
		input string
		want  []string
	}{
		{"/", []string{"/clear", "/compact", "/copy", "/init", "/undo", "/provider", "/models", "/mcp", "/variant", "/sessions", "/resume", "/search", "/exit", "/quit"}},
		{"/mo", []string{"/models"}},
		{"/MOD", []string{"/models"}},
		{"/zzz", nil},
		{"/models ", nil},
		{"hello", nil},
	}
	for _, tc := range cases {
		matches := commandMatches(tc.input)
		if len(matches) != len(tc.want) {
			t.Errorf("commandMatches(%q) returned %d matches, want %d", tc.input, len(matches), len(tc.want))
			continue
		}
		for i, want := range tc.want {
			if matches[i].name != want {
				t.Errorf("commandMatches(%q)[%d] = %q, want %q", tc.input, i, matches[i].name, want)
			}
		}
	}
}

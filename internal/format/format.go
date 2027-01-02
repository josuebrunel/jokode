// Package format holds small display-formatting helpers shared by the
// domain, application and presentation layers.
package format

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Clean strips control characters so model or terminal text cannot inject
// escape sequences or hide part of a command.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\t", "    "))
}

// Short truncates s to n runes on a single line.
func Short(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= n || n < 1 {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

// Kilo renders token counts with a K suffix above 1000.
func Kilo(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1000)
}

// Pct returns n as an integer percentage of of.
func Pct(n, of int) int {
	if of <= 0 {
		return 0
	}
	return n * 100 / of
}

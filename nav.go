package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

const (
	defaultGrepResults = 100
	maxGrepResults     = 500
	defaultGlobResults = 200
	maxGlobResults     = 1000
	defaultLSResults   = 200
	maxLSResults       = 1000
	defaultLSDepth     = 1
	maxLSDepth         = 5
	maxSearchFileSize  = 2 << 20 // 2 MiB
)

var alwaysSkippedDirs = map[string]bool{
	".git":         true,
	".jokod":       true,
	"vendor":       true,
	"node_modules": true,
}

// ---------------------------------------------------------------- ignore rules

type ignoreRule struct {
	pattern  string
	negate   bool
	dirOnly  bool
	anchored bool
}

type gitIgnore struct {
	rules []ignoreRule
}

func loadGitIgnore(root *os.Root) *gitIgnore {
	ig := &gitIgnore{}
	data, err := root.ReadFile(".gitignore")
	if err != nil {
		return ig
	}
	for _, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			rule.negate = true
			line = line[1:]
		}
		if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			rule.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			rule.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		line = strings.TrimPrefix(line, "./")
		if line == "" {
			continue
		}
		rule.pattern = line
		ig.rules = append(ig.rules, rule)
	}
	return ig
}

func (ig *gitIgnore) ignored(rel string, isDir bool) bool {
	if ig == nil || len(ig.rules) == 0 {
		return false
	}
	rel = path.Clean(strings.TrimPrefix(filepathToSlash(rel), "./"))
	ignored := false
	for _, rule := range ig.rules {
		if rule.dirOnly && !isDir {
			continue
		}
		target, pattern := rel, rule.pattern
		if !rule.anchored && !strings.Contains(pattern, "/") {
			target = path.Base(rel)
		}
		if globMatch(pattern, target) {
			ignored = !rule.negate
		}
	}
	return ignored
}

func filepathToSlash(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

// ---------------------------------------------------------------- glob matching

// globMatch matches slash-separated paths with *, ?, [...] and ** patterns.
func globMatch(pattern, name string) bool {
	pattern = strings.TrimPrefix(filepathToSlash(pattern), "./")
	name = filepathToSlash(name)
	re, err := regexp.Compile("^" + globToRegexp(pattern) + "$")
	if err != nil {
		return false
	}
	return re.MatchString(name)
}

func globToRegexp(pattern string) string {
	var b strings.Builder
	for i := 0; i < len(pattern); {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i += 2
				if i < len(pattern) && pattern[i] == '/' {
					b.WriteString("(?:.*/)?")
					i++
				} else {
					b.WriteString(".*")
				}
				continue
			}
			b.WriteString("[^/]*")
			i++
		case '?':
			b.WriteString("[^/]")
			i++
		case '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 0 {
				b.WriteString(`\[`)
				i++
				continue
			}
			body := pattern[i+1 : i+1+end]
			if strings.HasPrefix(body, "!") {
				body = "^" + body[1:]
			}
			// Escape regexp-special characters inside the class except
			// ranges ('-') and the leading negation ('^').
			var cls strings.Builder
			cls.WriteByte('[')
			for j := 0; j < len(body); j++ {
				ch := body[j]
				switch ch {
				case '\\', ']', '^':
					if ch == '^' && j == 0 {
						cls.WriteByte(ch)
					} else {
						cls.WriteByte('\\')
						cls.WriteByte(ch)
					}
				default:
					cls.WriteByte(ch)
				}
			}
			cls.WriteByte(']')
			b.WriteString(cls.String())
			i += end + 2
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
			i++
		}
	}
	return b.String()
}

func matchFilePattern(pattern, rel string) bool {
	pattern = strings.TrimPrefix(filepathToSlash(pattern), "./")
	if pattern == "" {
		return true
	}
	if !strings.Contains(pattern, "/") {
		return globMatch(pattern, path.Base(rel))
	}
	return globMatch(pattern, filepathToSlash(rel))
}

// ---------------------------------------------------------------- project walking

func cleanRelativePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return ".", nil
	}
	p = filepathToSlash(p)
	cleaned := path.Clean(p)
	if path.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q must be relative to the project root", p)
	}
	return cleaned, nil
}

// walkProject visits regular files under start in deterministic order. It
// skips symlinks, always-skipped directories, and gitignored entries.
func walkProject(root *os.Root, start string, ig *gitIgnore, visit func(rel string, info os.FileInfo) bool) error {
	start, err := cleanRelativePath(start)
	if err != nil {
		return err
	}
	info, err := root.Lstat(start)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if !info.IsDir() {
		if !visit(start, info) {
			return nil
		}
		return nil
	}
	var walk func(dir string) bool
	walk = func(dir string) bool {
		f, err := root.Open(dir)
		if err != nil {
			if dir == start {
				return true
			}
			return true
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return true
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() && alwaysSkippedDirs[name] {
				continue
			}
			rel := name
			if dir != "." {
				rel = path.Join(dir, name)
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			isDir := info.IsDir()
			if ig != nil && ig.ignored(rel, isDir) {
				continue
			}
			if !visit(rel, info) {
				return false
			}
			if isDir {
				if !walk(rel) {
					return false
				}
			}
		}
		return true
	}
	walk(start)
	return nil
}

func projectFiles(root *os.Root, start string, ig *gitIgnore) ([]string, error) {
	var files []string
	err := walkProject(root, start, ig, func(rel string, info os.FileInfo) bool {
		if !info.IsDir() {
			files = append(files, rel)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// ---------------------------------------------------------------- grep

type grepRange struct {
	start int
	end   int
}

type grepFileResult struct {
	rel     string
	lines   []string
	matched map[int]bool
	ranges  []grepRange
}

func runGrep(root *os.Root, a toolArgs) (string, error) {
	if a.Pattern == "" {
		return "", fmt.Errorf("pattern cannot be empty")
	}
	pattern := a.Pattern
	if a.Literal {
		pattern = regexp.QuoteMeta(pattern)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("invalid pattern: %w", err)
	}
	base := a.Path
	if base == "" {
		base = "."
	}
	base, err = cleanRelativePath(base)
	if err != nil {
		return "", err
	}
	context := a.Context
	if context < 0 {
		context = 0
	}
	if context > 5 {
		context = 5
	}
	maxResults := a.MaxResults
	if maxResults <= 0 {
		maxResults = defaultGrepResults
	}
	if maxResults > maxGrepResults {
		maxResults = maxGrepResults
	}
	ig := loadGitIgnore(root)
	files, err := projectFiles(root, base, ig)
	if err != nil {
		return "", err
	}
	var results []grepFileResult
	totalMatches := 0
	limited := false
	for _, rel := range files {
		if a.Include != "" && !matchFilePattern(a.Include, rel) {
			continue
		}
		if a.Exclude != "" && matchFilePattern(a.Exclude, rel) {
			continue
		}
		content, ok := readSearchFile(root, rel)
		if !ok {
			continue
		}
		rawLines := strings.Split(content, "\n")
		if strings.HasSuffix(content, "\n") {
			rawLines = rawLines[:len(rawLines)-1]
		}
		matched := map[int]bool{}
		for i, line := range rawLines {
			if !re.MatchString(line) {
				continue
			}
			if totalMatches >= maxResults {
				limited = true
				break
			}
			matched[i] = true
			totalMatches++
			if totalMatches >= maxResults {
				limited = true
			}
		}
		if len(matched) > 0 {
			results = append(results, grepFileResult{
				rel:     rel,
				lines:   rawLines,
				matched: matched,
				ranges:  buildGrepRanges(rawLines, matched, context),
			})
		}
		if limited {
			break
		}
	}
	if len(results) == 0 {
		return "no matches found", nil
	}
	sort.Slice(results, func(i, j int) bool { return results[i].rel < results[j].rel })
	var b strings.Builder
	for ri, result := range results {
		for gi, r := range result.ranges {
			if ri > 0 || gi > 0 {
				b.WriteString("--\n")
			}
			for i := r.start; i <= r.end; i++ {
				if result.matched[i] {
					fmt.Fprintf(&b, "%s:%d: %s\n", result.rel, i+1, result.lines[i])
				} else {
					fmt.Fprintf(&b, "%s-%d- %s\n", result.rel, i+1, result.lines[i])
				}
			}
		}
	}
	if limited {
		fmt.Fprintf(&b, "[results limited to %d matches; narrow the search or increase max_results]\n", maxResults)
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func buildGrepRanges(lines []string, matched map[int]bool, context int) []grepRange {
	keys := make([]int, 0, len(matched))
	for line := range matched {
		keys = append(keys, line)
	}
	sort.Ints(keys)
	var ranges []grepRange
	for _, line := range keys {
		start := line - context
		if start < 0 {
			start = 0
		}
		end := line + context
		if end >= len(lines) {
			end = len(lines) - 1
		}
		if len(ranges) > 0 && start <= ranges[len(ranges)-1].end+1 {
			if end > ranges[len(ranges)-1].end {
				ranges[len(ranges)-1].end = end
			}
			continue
		}
		ranges = append(ranges, grepRange{start: start, end: end})
	}
	return ranges
}

func readSearchFile(root *os.Root, rel string) (string, bool) {
	info, err := root.Lstat(rel)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxSearchFileSize {
		return "", false
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSearchFileSize+1))
	if err != nil || len(data) > maxSearchFileSize {
		return "", false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false // binary file
	}
	return string(data), true
}

// ---------------------------------------------------------------- glob

func runGlob(root *os.Root, a toolArgs) (string, error) {
	pattern := strings.TrimSpace(a.Pattern)
	if pattern == "" {
		return "", fmt.Errorf("pattern cannot be empty")
	}
	maxResults := a.MaxResults
	if maxResults <= 0 {
		maxResults = defaultGlobResults
	}
	if maxResults > maxGlobResults {
		maxResults = maxGlobResults
	}
	ig := loadGitIgnore(root)
	files, err := projectFiles(root, ".", ig)
	if err != nil {
		return "", err
	}
	var matches []string
	for _, rel := range files {
		if matchFilePattern(pattern, rel) {
			matches = append(matches, rel)
		}
	}
	sort.Strings(matches)
	limited := false
	if len(matches) > maxResults {
		matches = matches[:maxResults]
		limited = true
	}
	if len(matches) == 0 {
		return "no files matched", nil
	}
	out := strings.Join(matches, "\n")
	if limited {
		out += fmt.Sprintf("\n[results limited to %d files; narrow the pattern or increase max_results]", maxResults)
	}
	return out, nil
}

// ---------------------------------------------------------------- ls

func runLS(root *os.Root, a toolArgs) (string, error) {
	base := a.Path
	if base == "" {
		base = "."
	}
	base, err := cleanRelativePath(base)
	if err != nil {
		return "", err
	}
	depth := a.Depth
	if depth <= 0 {
		depth = defaultLSDepth
	}
	if depth > maxLSDepth {
		depth = maxLSDepth
	}
	maxResults := a.MaxResults
	if maxResults <= 0 {
		maxResults = defaultLSResults
	}
	if maxResults > maxLSResults {
		maxResults = maxLSResults
	}
	info, err := root.Lstat(base)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("path %q is a symlink", base)
	}
	if !info.IsDir() {
		return base, nil
	}
	ig := loadGitIgnore(root)
	var lines []string
	limited := false
	indentBase := 0
	if base != "." {
		lines = append(lines, base+"/")
		indentBase = 1
	}
	var list func(dir string, level int)
	list = func(dir string, level int) {
		if limited || level > depth {
			return
		}
		f, err := root.Open(dir)
		if err != nil {
			return
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return
		}
		sort.Slice(entries, func(i, j int) bool {
			di, dj := entries[i].IsDir(), entries[j].IsDir()
			if di != dj {
				return di
			}
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() && alwaysSkippedDirs[name] {
				continue
			}
			rel := name
			if dir != "." {
				rel = path.Join(dir, name)
			}
			fi, err := entry.Info()
			if err != nil || fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			isDir := fi.IsDir()
			if ig.ignored(rel, isDir) {
				continue
			}
			if len(lines) >= maxResults {
				limited = true
				return
			}
			label := name
			if isDir {
				label += "/"
			}
			lines = append(lines, strings.Repeat("  ", level-1+indentBase)+label)
			if isDir && level < depth {
				list(rel, level+1)
			}
		}
	}
	list(base, 1)
	if len(lines) == 0 {
		return "(empty directory)", nil
	}
	out := strings.Join(lines, "\n")
	if limited {
		out += fmt.Sprintf("\n[results limited to %d entries; use a smaller depth or max_results]", maxResults)
	}
	return out, nil
}

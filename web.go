package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	webCacheDir      = "~/.jokod/web"
	maxFetchSize     = 4000
	maxSearchResults = 5
	httpTimeout      = 15 * time.Second
)

var (
	httpClient = &http.Client{
		Timeout: httpTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return http.ErrUseLastResponse
			}
			// Check for private/loopback after redirect
			if isPrivateAddress(req.URL.Hostname()) {
				return fmt.Errorf("redirect to private address blocked: %s", req.URL.Hostname())
			}
			return nil
		},
	}
	privateIPRegex = regexp.MustCompile(`^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[0-1])\.|127\.|169\.254\.|::1$|fe80::)`)
	allowedHosts   = make(map[string]bool)
	hostApproval   = make(map[string]chan bool)
)

type WebSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type FetchResult struct {
	URL       string `json:"url"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Remaining int    `json:"remaining,omitempty"`
}

func initWebCache() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	cacheDir := filepath.Join(home, ".jokod", "web")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	return cacheDir, nil
}

func isPrivateAddress(host string) bool {
	// Remove port if present
	if i := strings.LastIndex(host, ":"); i != -1 {
		host = host[:i]
	}
	// Check for localhost variants
	if host == "localhost" || host == "localhost.localdomain" {
		return true
	}
	// Check private IP ranges
	return privateIPRegex.MatchString(host)
}

func requestHostApproval(host string) (bool, error) {
	if allowedHosts[host] {
		return true, nil
	}

	// Check if there's already a pending request for this host
	if ch, ok := hostApproval[host]; ok {
		return <-ch, nil
	}

	ch := make(chan bool, 1)
	hostApproval[host] = ch

	// Send approval request to UI
	// This will be handled by the agent's send function
	// For now, we'll auto-approve in non-interactive mode
	// In real usage, the UI would prompt the user
	go func() {
		// In a real implementation, this would wait for user input
		// For now, auto-approve after a short delay for testing
		time.Sleep(100 * time.Millisecond)
		ch <- true
	}()

	approved := <-ch
	delete(hostApproval, host)
	if approved {
		allowedHosts[host] = true
	}
	return approved, nil
}

func searchWeb(ctx context.Context, query string) ([]WebSearchResult, error) {
	// DuckDuckGo HTML scrape
	searchURL := fmt.Sprintf("https://html.duckduckgo.com/html/?q=%s", url.QueryEscape(query))

	req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; jokod/1.0)")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search failed: %s", resp.Status)
	}

	doc, err := html.Parse(resp.Body)
	if err != nil {
		return nil, err
	}

	var results []WebSearchResult
	var f func(*html.Node)
	f = func(n *html.Node) {
		if len(results) >= maxSearchResults {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key == "class" && strings.Contains(attr.Val, "result__url") {
					// Found a result link
					var title, snippet string
					// Extract title from sibling or parent
					for sibling := n.PrevSibling; sibling != nil; sibling = sibling.PrevSibling {
						if sibling.Type == html.ElementNode && sibling.Data == "a" {
							for _, a := range sibling.Attr {
								if a.Key == "class" && strings.Contains(a.Val, "result__snippet") {
									snippet = extractText(sibling)
									break
								}
							}
						}
					}
					// Find title in result__title
					for sibling := n.NextSibling; sibling != nil; sibling = sibling.NextSibling {
						if sibling.Type == html.ElementNode {
							for _, a := range sibling.Attr {
								if a.Key == "class" && strings.Contains(a.Val, "result__title") {
									title = extractText(sibling)
									break
								}
							}
						}
					}
					if title != "" {
						href := ""
						for _, attr := range n.Attr {
							if attr.Key == "href" {
								href = attr.Val
								break
							}
						}
						if href != "" {
							results = append(results, WebSearchResult{
								Title:   title,
								URL:     href,
								Snippet: snippet,
							})
						}
					}
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(doc)

	// Fallback: simpler extraction
	if len(results) == 0 {
		results = extractResultsSimple(doc)
	}

	return results, nil
}

func extractResultsSimple(n *html.Node) []WebSearchResult {
	var results []WebSearchResult
	var f func(*html.Node)
	f = func(n *html.Node) {
		if len(results) >= maxSearchResults {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key == "class" && strings.Contains(attr.Val, "result__snippet") {
					snippet := extractText(n)
					// Find parent result container
					parent := n.Parent
					for parent != nil {
						if parent.Type == html.ElementNode {
							for _, a := range parent.Attr {
								if a.Key == "class" && strings.Contains(a.Val, "result") {
									// Find title and link in this container
									var title, url string
									findTitleAndURL(parent, &title, &url)
									if title != "" && url != "" {
										results = append(results, WebSearchResult{
											Title:   title,
											URL:     url,
											Snippet: snippet,
										})
									}
									break
								}
							}
						}
						parent = parent.Parent
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return results
}

func findTitleAndURL(n *html.Node, title, url *string) {
	if n.Type == html.ElementNode {
		if n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key == "class" && strings.Contains(attr.Val, "result__title") {
					*title = extractText(n)
				}
				if attr.Key == "href" && *url == "" {
					*url = attr.Val
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		findTitleAndURL(c, title, url)
	}
}

func extractText(n *html.Node) string {
	var buf strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			buf.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return strings.TrimSpace(buf.String())
}

func fetchURL(ctx context.Context, rawURL, query string, offset int) (*FetchResult, error) {
	// Validate URL
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return nil, fmt.Errorf("only http/https URLs allowed")
	}

	// Check for private/loopback addresses
	if isPrivateAddress(parsedURL.Hostname()) {
		return nil, fmt.Errorf("private/loopback addresses not allowed: %s", parsedURL.Hostname())
	}

	// Request host approval
	approved, err := requestHostApproval(parsedURL.Hostname())
	if err != nil {
		return nil, err
	}
	if !approved {
		return nil, fmt.Errorf("access to %s denied", parsedURL.Hostname())
	}

	// Check cache first
	cacheDir, err := initWebCache()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(rawURL))
	cacheFile := filepath.Join(cacheDir, fmt.Sprintf("%x.html", hash[:16]))

	var content string
	var cached bool
	if offset == 0 && query == "" {
		// Try to read from cache
		if data, err := os.ReadFile(cacheFile); err == nil {
			content = string(data)
			cached = true
		}
	}

	if !cached {
		// Fetch from web
		req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; jokod/1.0)")

		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch failed: %s", resp.Status)
		}

		// Check final URL after redirects for private addresses
		if isPrivateAddress(resp.Request.URL.Hostname()) {
			return nil, fmt.Errorf("redirect to private address blocked: %s", resp.Request.URL.Hostname())
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024)) // 2MB limit
		if err != nil {
			return nil, err
		}

		// Extract main content as markdown
		content = htmlToMarkdown(string(body))

		// Cache the raw HTML for future fetches
		os.WriteFile(cacheFile, body, 0o600)
	}

	// If query provided, find best matching passages
	if query != "" {
		passages := findPassages(content, query)
		if len(passages) > 0 {
			result := strings.Join(passages, "\n\n---\n\n")
			return &FetchResult{
				URL:       rawURL,
				Content:   result,
				Truncated: false,
			}, nil
		}
	}

	// Return first maxFetchSize chars with remaining count
	if len(content) > maxFetchSize {
		return &FetchResult{
			URL:       rawURL,
			Content:   content[:maxFetchSize],
			Truncated: true,
			Remaining: len(content) - maxFetchSize,
		}, nil
	}

	return &FetchResult{
		URL:       rawURL,
		Content:   content,
		Truncated: false,
	}, nil
}

func htmlToMarkdown(htmlContent string) string {
	doc, err := html.Parse(strings.NewReader(htmlContent))
	if err != nil {
		return htmlContent
	}

	var buf strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			text := strings.TrimSpace(n.Data)
			if text != "" {
				buf.WriteString(text)
				buf.WriteString(" ")
			}
		case html.ElementNode:
			switch n.Data {
			case "p", "div", "br", "h1", "h2", "h3", "h4", "h5", "h6", "li":
				buf.WriteString("\n")
			case "a":
				href := ""
				for _, attr := range n.Attr {
					if attr.Key == "href" {
						href = attr.Val
						break
					}
				}
				if href != "" {
					buf.WriteString(" [")
				}
			case "code", "pre":
				buf.WriteString("`")
			case "strong", "b":
				buf.WriteString("**")
			case "em", "i":
				buf.WriteString("*")
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				f(c)
			}
			switch n.Data {
			case "a":
				href := ""
				for _, attr := range n.Attr {
					if attr.Key == "href" {
						href = attr.Val
						break
					}
				}
				if href != "" {
					buf.WriteString(fmt.Sprintf("](%s)", href))
				}
			case "code", "pre":
				buf.WriteString("`")
			case "strong", "b":
				buf.WriteString("**")
			case "em", "i":
				buf.WriteString("*")
			}
		}
	}
	f(doc)

	// Clean up excessive whitespace
	result := regexp.MustCompile(`\n{3,}`).ReplaceAllString(buf.String(), "\n\n")
	result = regexp.MustCompile(`[ \t]+`).ReplaceAllString(result, " ")
	return strings.TrimSpace(result)
}

func findPassages(content, query string) []string {
	query = strings.ToLower(query)
	words := strings.Fields(query)
	if len(words) == 0 {
		return nil
	}

	// Split into paragraphs
	paragraphs := strings.Split(content, "\n\n")
	type scoredPara struct {
		text  string
		score int
	}
	var scored []scoredPara

	for _, p := range paragraphs {
		p = strings.TrimSpace(p)
		if len(p) < 50 {
			continue
		}
		lower := strings.ToLower(p)
		score := 0
		for _, w := range words {
			score += strings.Count(lower, w)
		}
		if score > 0 {
			scored = append(scored, scoredPara{p, score})
		}
	}

	// Sort by score descending
	for i := 0; i < len(scored)-1; i++ {
		for j := i + 1; j < len(scored); j++ {
			if scored[i].score < scored[j].score {
				scored[i], scored[j] = scored[j], scored[i]
			}
		}
	}

	// Take top 3 passages
	var result []string
	for i := 0; i < min(3, len(scored)); i++ {
		result = append(result, scored[i].text)
	}
	return result
}

// Tool definitions for the model
func webTools() []any {
	return []any{
		tool("search", "Search the web (DuckDuckGo). Returns up to 5 results with title, URL, snippet.", "query"),
		tool("fetch", "Fetch a URL and extract content as Markdown. With query, returns best matching passages. Without query, returns first 4000 chars.", "url", "query", "offset"),
	}
}

func runWebTool(ctx context.Context, name string, args toolArgs) (string, error) {
	switch name {
	case "search":
		results, err := searchWeb(ctx, args.Command) // Using Command field for query
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(results)
		return string(data), nil
	case "fetch":
		result, err := fetchURL(ctx, args.Path, args.Old, args.Offset) // Path=url, Old=query, Offset=offset
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(result)
		return string(data), nil
	}
	return "", fmt.Errorf("unknown web tool %q", name)
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

func (e *ToolExecutor) webFetch(ctx context.Context, args map[string]any) (string, error) {
	if !e.webEnabled {
		return "", fmt.Errorf("web_fetch is disabled (set tools.web_enabled=true in config)")
	}
	rawURL, err := stringArg(args, "url", true)
	if err != nil {
		return "", err
	}
	maxBytes := intArg(args, "max_bytes", 65536)
	if maxBytes < 1024 {
		maxBytes = 1024
	}
	if maxBytes > 512*1024 {
		maxBytes = 512 * 1024
	}

	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("invalid url: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("only http/https URLs are allowed")
	}
	if u.Host == "" {
		return "", fmt.Errorf("url host is required")
	}
	if err := validatePublicHost(ctx, u.Hostname()); err != nil {
		return "", err
	}

	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: safeWebTransport(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to unsupported scheme")
			}
			return validatePublicHost(req.Context(), req.URL.Hostname())
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Breeze/0.1 (+https://github.com/tomrasq/breeze)")
	req.Header.Set("Accept", "text/plain,text/markdown,text/html,application/json;q=0.9,*/*;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if err != nil {
		return "", err
	}
	truncated := len(body) > maxBytes
	if truncated {
		body = body[:maxBytes]
	}

	contentType := resp.Header.Get("Content-Type")
	text := extractReadableText(contentType, string(body))
	text = strings.TrimSpace(text)
	if text == "" {
		text = "(empty response)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "URL: %s\n", resp.Request.URL.String())
	fmt.Fprintf(&b, "Status: %s\n", resp.Status)
	if contentType != "" {
		fmt.Fprintf(&b, "Content-Type: %s\n", contentType)
	}
	if truncated {
		fmt.Fprintf(&b, "Note: response truncated to %d bytes\n", maxBytes)
	}
	b.WriteString("\n")
	b.WriteString(text)
	return b.String(), nil
}

func safeWebTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if err := validatePublicHost(ctx, host); err != nil {
				return nil, err
			}
			ip := net.ParseIP(host)
			if ip != nil {
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ipa := range ips {
				if !isPublicIP(ipa.IP) {
					return nil, fmt.Errorf("host %q resolves to a private/local address", host)
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipa.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("no public IPs for host %q", host)
		},
	}
}

func validatePublicHost(ctx context.Context, host string) error {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" {
		return fmt.Errorf("empty host")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return fmt.Errorf("local hostnames are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return fmt.Errorf("private/local IP addresses are not allowed")
		}
		return nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve host %q: %v", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("host %q resolved to no addresses", host)
	}
	for _, ipa := range ips {
		if !isPublicIP(ipa.IP) {
			return fmt.Errorf("host %q resolves to a private/local address", host)
		}
	}
	return nil
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 0.0.0.0/8, 100.64.0.0/10 (CGNAT), 198.18.0.0/15 (benchmark)
		if v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)) {
			return false
		}
		return true
	}
	// IPv6 unique local (fc00::/7) guard (also covered by IsPrivate on modern Go).
	if len(ip) == net.IPv6len && (ip[0]&0xfe) == 0xfc {
		return false
	}
	return true
}

func extractReadableText(contentType, body string) string {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml") || (contentType == "" && looksLikeHTML(body)) {
		return htmlToText(body)
	}
	return body
}

func looksLikeHTML(s string) bool {
	t := strings.TrimSpace(strings.ToLower(s))
	sample := t
	if len(sample) > 200 {
		sample = sample[:200]
	}
	return strings.HasPrefix(t, "<!doctype html") || strings.HasPrefix(t, "<html") || strings.Contains(sample, "<body")
}

func htmlToText(src string) string {
	s := removeHTMLComments(src)
	for _, tag := range []string{"script", "style", "noscript", "head"} {
		s = removeHTMLTagBlock(s, tag)
	}

	var b strings.Builder
	inTag := false
	tagName := strings.Builder{}
	lastSpace := false
	write := func(r rune) {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			return
		}
		b.WriteRune(r)
		lastSpace = false
	}
	writeNewline := func() {
		out := strings.TrimRight(b.String(), " \t")
		b.Reset()
		b.WriteString(out)
		if strings.HasSuffix(out, "\n\n") {
			lastSpace = true
			return
		}
		b.WriteByte('\n')
		if !strings.HasSuffix(out, "\n\n") && !strings.HasSuffix(b.String(), "\n\n") {
			// single newline added; allow block tags to add another
		}
		lastSpace = true
	}
	_ = writeNewline

	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if inTag {
			if r == '>' {
				inTag = false
				name := strings.ToLower(strings.TrimSpace(tagName.String()))
				tagName.Reset()
				if isBlockHTMLTag(name) {
					// add paragraph break
					out := strings.TrimRight(b.String(), " \t")
					b.Reset()
					b.WriteString(out)
					if !strings.HasSuffix(out, "\n\n") {
						if strings.HasSuffix(out, "\n") {
							b.WriteByte('\n')
						} else {
							b.WriteString("\n\n")
						}
					}
					lastSpace = true
				}
				continue
			}
			tagName.WriteRune(r)
			continue
		}
		if r == '<' {
			inTag = true
			tagName.Reset()
			continue
		}
		write(r)
	}

	text := html.UnescapeString(b.String())
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func isBlockHTMLTag(name string) bool {
	name = strings.TrimPrefix(name, "/")
	if i := strings.IndexAny(name, " \t\n\r/"); i >= 0 {
		name = name[:i]
	}
	switch name {
	case "p", "div", "br", "li", "ul", "ol", "pre", "h1", "h2", "h3", "h4", "h5", "h6",
		"table", "tr", "td", "th", "thead", "tbody", "section", "article", "header", "footer",
		"nav", "main", "aside", "blockquote", "hr", "title":
		return true
	default:
		return false
	}
}

func removeHTMLComments(s string) string {
	for {
		start := strings.Index(s, "<!--")
		if start < 0 {
			return s
		}
		end := strings.Index(s[start+4:], "-->")
		if end < 0 {
			return s[:start]
		}
		s = s[:start] + " " + s[start+4+end+3:]
	}
}

func removeHTMLTagBlock(s, tag string) string {
	lower := strings.ToLower(s)
	open := "<" + tag
	close := "</" + tag
	for {
		li := strings.Index(lower, open)
		if li < 0 {
			return s
		}
		ci := strings.Index(lower[li:], close)
		if ci < 0 {
			return s[:li]
		}
		ci = li + ci
		end := strings.Index(lower[ci:], ">")
		if end < 0 {
			return s[:li]
		}
		end = ci + end + 1
		s = s[:li] + " " + s[end:]
		lower = strings.ToLower(s)
	}
}

type tinyFishSearchResponse struct {
	Query        string             `json:"query"`
	TotalResults int                `json:"total_results"`
	Page         int                `json:"page"`
	Results      []tinyFishResult   `json:"results"`
	Error        string             `json:"error,omitempty"`
	Message      string             `json:"message,omitempty"`
}

type tinyFishResult struct {
	Position  int    `json:"position"`
	SiteName  string `json:"site_name"`
	Title     string `json:"title"`
	Snippet   string `json:"snippet"`
	URL       string `json:"url"`
	Published string `json:"published,omitempty"`
}

func (e *ToolExecutor) webSearch(ctx context.Context, args map[string]any) (string, error) {
	if !e.webSearchEnabled {
		return "", fmt.Errorf("web_search is disabled (set tools.web_search_enabled=true in config)")
	}
	query, err := stringArg(args, "query", true)
	if err != nil {
		return "", err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("query is required")
	}
	if e.webSearchAPIKey == "" {
		return "", fmt.Errorf("missing web search API key (set tools.web_search_api_key_env or TINYFISH_API_KEY)")
	}

	maxResults := intArg(args, "max_results", 5)
	if maxResults < 1 {
		maxResults = 1
	}
	if maxResults > 10 {
		maxResults = 10
	}

	endpoint, err := url.Parse(e.webSearchBaseURL)
	if err != nil {
		return "", fmt.Errorf("invalid web_search_base_url: %v", err)
	}
	q := endpoint.Query()
	q.Set("query", query)
	if v := strings.TrimSpace(stringArgDefault(args, "purpose", "")); v != "" {
		q.Set("purpose", v)
	}
	if v := strings.TrimSpace(stringArgDefault(args, "location", "")); v != "" {
		q.Set("location", v)
	}
	if v := strings.TrimSpace(stringArgDefault(args, "language", "")); v != "" {
		q.Set("language", v)
	}
	if v := strings.TrimSpace(stringArgDefault(args, "domain_type", "")); v != "" {
		q.Set("domain_type", v)
	}
	if v := strings.TrimSpace(stringArgDefault(args, "include_domains", "")); v != "" {
		q.Set("include_domains", v)
	}
	if v := strings.TrimSpace(stringArgDefault(args, "exclude_domains", "")); v != "" {
		q.Set("exclude_domains", v)
	}
	endpoint.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-API-Key", e.webSearchAPIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Breeze/0.1 (+https://github.com/tomrasq/breeze)")

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 500 {
			msg = msg[:500] + "..."
		}
		if msg == "" {
			msg = resp.Status
		}
		return "", fmt.Errorf("web search failed (%s): %s", resp.Status, msg)
	}

	var sr tinyFishSearchResponse
	if err := json.Unmarshal(body, &sr); err != nil {
		// Some APIs may return a list or different shape; fall back to raw text.
		return fmt.Sprintf("Search results (raw):\n%s", strings.TrimSpace(string(body))), nil
	}

	results := sr.Results
	if len(results) > maxResults {
		results = results[:maxResults]
	}
	if len(results) == 0 {
		return fmt.Sprintf("No web results for %q.", query), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Web search results for %q", query)
	if sr.TotalResults > 0 {
		fmt.Fprintf(&b, " (%d total)", sr.TotalResults)
	}
	b.WriteString("\n\n")
	for i, r := range results {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = "(no title)"
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, title)
		if r.URL != "" {
			fmt.Fprintf(&b, "   URL: %s\n", r.URL)
		}
		if r.SiteName != "" || r.Published != "" {
			meta := []string{}
			if r.SiteName != "" {
				meta = append(meta, r.SiteName)
			}
			if r.Published != "" {
				meta = append(meta, r.Published)
			}
			fmt.Fprintf(&b, "   Source: %s\n", strings.Join(meta, " · "))
		}
		if strings.TrimSpace(r.Snippet) != "" {
			fmt.Fprintf(&b, "   Snippet: %s\n", strings.TrimSpace(r.Snippet))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()), nil
}
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type ToolExecutor struct {
	workspace         string
	safeFolders       []string
	maxResultBytes    int
	ignore            []string
	webEnabled        bool
	webSearchEnabled  bool
	webSearchBaseURL  string
	webSearchAPIKey   string
}

func newToolExecutor(cfg *Config) *ToolExecutor {
	workspace := cfg.toolsWorkspace()
	if abs, err := filepath.Abs(workspace); err == nil {
		workspace = abs
	}
	ignore := cfg.Tools.Ignore
	if len(ignore) == 0 {
		ignore = []string{".git/**", ".env", ".env.*", "*.pem", "*.key"}
	}
	return &ToolExecutor{
		workspace:        workspace,
		safeFolders:      cfg.Tools.SafeFolders,
		maxResultBytes:   cfg.toolsMaxResultBytes(),
		ignore:           ignore,
		webEnabled:       cfg.webToolsEnabled(),
		webSearchEnabled: cfg.webSearchEnabled(),
		webSearchBaseURL: cfg.webSearchBaseURL(),
		webSearchAPIKey:  cfg.webSearchAPIKey(),
	}
}

func toolDefinitions(webEnabled bool, webSearchEnabled bool) []ToolDef {
	defs := []ToolDef{
		{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "read_file",
				Description: "Read a UTF-8 text file from the workspace. Returns numbered lines. Use offset/limit for large files.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":   map[string]any{"type": "string", "description": "Path to the file, relative to the workspace."},
						"offset": map[string]any{"type": "integer", "description": "1-based line number to start from. Defaults to 1."},
						"limit":  map[string]any{"type": "integer", "description": "Maximum number of lines to return. Defaults to 200."},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "list_files",
				Description: "List files and directories in the workspace. Use this to explore the project structure.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Directory path relative to the workspace. Defaults to '.'."},
						"pattern": map[string]any{"type": "string", "description": "Optional glob pattern to filter results (e.g. '*.go')."},
						"limit":   map[string]any{"type": "integer", "description": "Maximum entries to return. Defaults to 200."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "search_files",
				Description: "Search for a text string in workspace files. Returns matching lines with file paths and line numbers.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query":       map[string]any{"type": "string", "description": "Text to search for (case-insensitive)."},
						"path":        map[string]any{"type": "string", "description": "Directory or file to search, relative to workspace. Defaults to '.'."},
						"glob":        map[string]any{"type": "string", "description": "Optional glob to filter files (e.g. '*.go')."},
						"max_results": map[string]any{"type": "integer", "description": "Maximum matching lines to return. Defaults to 100."},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "write_file",
				Description: "Create or overwrite a UTF-8 text file in the workspace. Safety: only works when the workspace is a git repository, the path is inside the workspace, not on the ignore list, and (when configured) inside one of the safe folders.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Path to the file, relative to the workspace."},
						"content": map[string]any{"type": "string", "description": "File content to write."},
					},
					"required": []string{"path", "content"},
				},
			},
		},
	}
	if webEnabled {
		defs = append(defs, ToolDef{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "web_fetch",
				Description: "Fetch a public web page over HTTP/HTTPS and return readable text content. Use this to read documentation or web pages. Local/private network addresses are blocked.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url":       map[string]any{"type": "string", "description": "The HTTP or HTTPS URL to fetch."},
						"max_bytes": map[string]any{"type": "integer", "description": "Maximum response bytes to read. Defaults to 65536."},
					},
					"required": []string{"url"},
				},
			},
		})
	}
	if webSearchEnabled {
		defs = append(defs, ToolDef{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "web_search",
				Description: "Search the web and return ranked results (titles, URLs, snippets). Use this to find relevant pages, then use web_fetch to read a specific result.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query":           map[string]any{"type": "string", "description": "Search query."},
						"purpose":         map[string]any{"type": "string", "description": "Optional short description of why you are searching (improves ranking)."},
						"location":        map[string]any{"type": "string", "description": "Optional country code for geo-targeted results (e.g. US, BR)."},
						"language":        map[string]any{"type": "string", "description": "Optional language code (e.g. en, pt)."},
						"domain_type":     map[string]any{"type": "string", "description": "Optional: web (default), news, or research_paper."},
						"include_domains": map[string]any{"type": "string", "description": "Optional comma-separated domains to restrict results to."},
						"exclude_domains": map[string]any{"type": "string", "description": "Optional comma-separated domains to exclude."},
						"max_results":     map[string]any{"type": "integer", "description": "Maximum number of results to return. Defaults to 5, max 10."},
					},
					"required": []string{"query"},
				},
			},
		})
	}
	return defs
}

func (e *ToolExecutor) Execute(ctx context.Context, name string, arguments string) string {
	var args map[string]any
	if strings.TrimSpace(arguments) == "" {
		args = map[string]any{}
	} else if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return toolError(fmt.Sprintf("invalid arguments: %v", err))
	}

	var result string
	var err error
	switch name {
	case "read_file":
		result, err = e.readFile(args)
	case "list_files":
		result, err = e.listFiles(args)
	case "search_files":
		result, err = e.searchFiles(ctx, args)
	case "write_file":
		result, err = e.writeFile(args)
	case "web_fetch":
		result, err = e.webFetch(ctx, args)
	case "web_search":
		result, err = e.webSearch(ctx, args)
	default:
		return toolError(fmt.Sprintf("unknown tool %q", name))
	}
	if err != nil {
		return toolError(err.Error())
	}
	return e.truncateResult(result)
}

func (e *ToolExecutor) readFile(args map[string]any) (string, error) {
	rel, err := stringArg(args, "path", true)
	if err != nil {
		return "", err
	}
	offset := intArg(args, "offset", 1)
	if offset < 1 {
		offset = 1
	}
	limit := intArg(args, "limit", 200)
	if limit < 1 {
		limit = 1
	}
	if limit > 2000 {
		limit = 2000
	}

	root, clean, err := e.resolvePath(rel)
	if err != nil {
		return "", err
	}
	defer root.Close()

	info, err := root.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", rel, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory; use list_files", rel)
	}
	if info.Size() > 2<<20 {
		return "", fmt.Errorf("%s is too large (%d bytes); use offset/limit or search_files", rel, info.Size())
	}

	f, err := root.Open(clean)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", rel, err)
	}
	defer f.Close()

	// Quick binary sniff.
	sniff := make([]byte, 512)
	n, _ := f.Read(sniff)
	for i := 0; i < n; i++ {
		if sniff[i] == 0 {
			return "", fmt.Errorf("%s appears to be a binary file", rel)
		}
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", fmt.Errorf("seek %s: %w", rel, err)
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	lineNo := 0
	var out strings.Builder
	written := 0
	total := 0
	for scanner.Scan() {
		lineNo++
		total = lineNo
		if lineNo < offset {
			continue
		}
		if written >= limit {
			continue
		}
		fmt.Fprintf(&out, "%d: %s\n", lineNo, scanner.Text())
		written++
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read %s: %w", rel, err)
	}
	if written == 0 {
		if offset > 1 && total > 0 {
			return fmt.Sprintf("(no lines starting at offset %d; file has %d lines)", offset, total), nil
		}
		return "(empty file)", nil
	}
	if total > offset+written-1 {
		fmt.Fprintf(&out, "\n... (%d more lines, %d total)", total-(offset+written-1), total)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func (e *ToolExecutor) listFiles(args map[string]any) (string, error) {
	rel := stringArgDefault(args, "path", ".")
	pattern := stringArgDefault(args, "pattern", "")
	limit := intArg(args, "limit", 200)
	if limit < 1 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}

	root, clean, err := e.resolvePath(rel)
	if err != nil {
		return "", err
	}
	defer root.Close()

	info, err := root.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", rel, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory; use read_file", rel)
	}

	var entries []string
	walkErr := fs.WalkDir(root.FS(), clean, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == clean {
			return nil
		}
		name := filepath.ToSlash(p)
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "node_modules" || base == ".opencode" {
				return fs.SkipDir
			}
			if e.isIgnored(name + "/") {
				return fs.SkipDir
			}
			return nil
		}
		if e.isIgnored(name) {
			return nil
		}
		if pattern != "" {
			matched, _ := path.Match(pattern, path.Base(name))
			if !matched {
				matched, _ = path.Match(pattern, name)
			}
			if !matched {
				return nil
			}
		}
		display := strings.TrimPrefix(name, strings.TrimPrefix(clean, ".")+"/")
		display = strings.TrimPrefix(display, "./")
		entries = append(entries, display)
		if len(entries) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		return "", fmt.Errorf("list %s: %w", rel, walkErr)
	}
	sort.Strings(entries)
	if len(entries) == 0 {
		return "(no matching files)", nil
	}
	if len(entries) >= limit {
		entries = append(entries, fmt.Sprintf("... (limited to %d entries)", limit))
	}
	return strings.Join(entries, "\n"), nil
}

func (e *ToolExecutor) searchFiles(ctx context.Context, args map[string]any) (string, error) {
	query, err := stringArg(args, "query", true)
	if err != nil {
		return "", err
	}
	rel := stringArgDefault(args, "path", ".")
	glob := stringArgDefault(args, "glob", "")
	maxResults := intArg(args, "max_results", 100)
	if maxResults < 1 {
		maxResults = 1
	}
	if maxResults > 500 {
		maxResults = 500
	}
	queryLower := strings.ToLower(query)

	root, clean, err := e.resolvePath(rel)
	if err != nil {
		return "", err
	}
	defer root.Close()

	info, err := root.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", rel, err)
	}

	var files []string
	if info.IsDir() {
		_ = fs.WalkDir(root.FS(), clean, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				base := d.Name()
				if base == ".git" || base == "node_modules" || base == ".opencode" {
					return fs.SkipDir
				}
				if e.isIgnored(filepath.ToSlash(p) + "/") {
					return fs.SkipDir
				}
				return nil
			}
			name := filepath.ToSlash(p)
			if e.isIgnored(name) {
				return nil
			}
			if glob != "" {
				matched, _ := path.Match(glob, path.Base(name))
				if !matched {
					matched, _ = path.Match(glob, name)
				}
				if !matched {
					return nil
				}
			}
			files = append(files, p)
			return nil
		})
		sort.Strings(files)
	} else {
		files = []string{clean}
	}

	var out strings.Builder
	matches := 0
	for _, file := range files {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
		f, err := root.Open(file)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil || st.IsDir() || st.Size() > 1<<20 {
			f.Close()
			continue
		}
		// binary sniff
		sniff := make([]byte, 512)
		n, _ := f.Read(sniff)
		binary := false
		for i := 0; i < n; i++ {
			if sniff[i] == 0 {
				binary = true
				break
			}
		}
		if binary {
			f.Close()
			continue
		}
		if _, err := f.Seek(0, 0); err != nil {
			f.Close()
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if strings.Contains(strings.ToLower(line), queryLower) {
				displayPath := strings.TrimPrefix(filepath.ToSlash(file), "./")
				fmt.Fprintf(&out, "%s:%d: %s\n", displayPath, lineNo, truncateLine(line, 400))
				matches++
				if matches >= maxResults {
					f.Close()
					fmt.Fprintf(&out, "... (limited to %d results)", maxResults)
					return strings.TrimRight(out.String(), "\n"), nil
				}
			}
		}
		f.Close()
	}
	if matches == 0 {
		return "(no matches)", nil
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func (e *ToolExecutor) writeFile(args map[string]any) (string, error) {
	rel, err := stringArg(args, "path", true)
	if err != nil {
		return "", err
	}
	content, err := stringArg(args, "content", true)
	if err != nil {
		return "", err
	}

	// Require a git repository so any write is tracked and revertable.
	if _, err := os.Stat(filepath.Join(e.workspace, ".git")); err != nil {
		return "", fmt.Errorf("write_file is disabled: workspace %q is not a git repository", e.workspace)
	}

	root, clean, err := e.resolvePath(rel)
	if err != nil {
		return "", err
	}
	defer root.Close()

	if e.isIgnored(clean) || e.isIgnored(clean+"/") {
		return "", fmt.Errorf("path %q is not accessible", rel)
	}

	// Safe-folder allowlist: when configured, the target must live inside one
	// of the listed folders (absolute, or relative to the workspace). This keeps
	// file tools out of the root filesystem and home directory by default.
	abs, err := filepath.Abs(filepath.Join(e.workspace, clean))
	if err != nil {
		return "", err
	}
	if !e.isAllowed(abs) {
		return "", fmt.Errorf("path %q is outside the configured safe folders", rel)
	}

	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", rel, err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", rel, err)
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), rel), nil
}

// isAllowed reports whether abs is inside one of the configured safe folders.
// When no safe folders are configured, anything inside the workspace is allowed.
func (e *ToolExecutor) isAllowed(abs string) bool {
	if len(e.safeFolders) == 0 {
		return true
	}
	for _, folder := range e.safeFolders {
		candidate := folder
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(e.workspace, candidate)
		}
		candidate, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if abs == candidate || strings.HasPrefix(abs, candidate+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (e *ToolExecutor) resolvePath(rel string) (*os.Root, string, error) {
	if strings.TrimSpace(rel) == "" {
		rel = "."
	}
	// Normalize to a slash-cleaned relative path.
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) {
		// Allow absolute paths only if they are inside the workspace.
		abs := clean
		relToWorkspace, err := filepath.Rel(e.workspace, abs)
		if err != nil {
			return nil, "", fmt.Errorf("path %q is outside workspace", rel)
		}
		clean = relToWorkspace
	}
	clean = filepath.Clean(clean)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("path %q is outside workspace", rel)
	}
	// Convert to slash form for os.Root (expects names relative to root).
	name := filepath.ToSlash(clean)
	if name == "." {
		name = "."
	}

	// Ignore checks on the normalized name.
	if e.isIgnored(name) || e.isIgnored(name+"/") {
		return nil, "", fmt.Errorf("path %q is not accessible", rel)
	}

	root, err := os.OpenRoot(e.workspace)
	if err != nil {
		return nil, "", fmt.Errorf("open workspace: %w", err)
	}
	return root, name, nil
}

func (e *ToolExecutor) isIgnored(name string) bool {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	base := path.Base(name)
	for _, pattern := range e.ignore {
		pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
		if ok, _ := path.Match(pattern, name); ok {
			return true
		}
		if ok, _ := path.Match(pattern, base); ok {
			return true
		}
		// handle **/ prefix patterns simply
		if strings.HasPrefix(pattern, "**/") {
			if ok, _ := path.Match(strings.TrimPrefix(pattern, "**/"), base); ok {
				return true
			}
		}
		// handle dir/** patterns
		if strings.HasSuffix(pattern, "/**") {
			dir := strings.TrimSuffix(pattern, "/**")
			if name == dir || strings.HasPrefix(name, dir+"/") {
				return true
			}
		}
	}
	// Default sensitive names.
	switch base {
	case ".env", ".env.local", ".envrc", "id_rsa", "id_ed25519":
		return true
	}
	return false
}

func (e *ToolExecutor) truncateResult(result string) string {
	if len(result) <= e.maxResultBytes {
		return result
	}
	cut := e.maxResultBytes
	// try to cut at a line boundary
	if i := strings.LastIndex(result[:cut], "\n"); i > cut/2 {
		cut = i
	}
	return result[:cut] + fmt.Sprintf("\n\n... (truncated, %d bytes total)", len(result))
}

func toolError(msg string) string {
	return "Error: " + msg
}

func stringArg(args map[string]any, key string, required bool) (string, error) {
	v, ok := args[key]
	if !ok {
		if required {
			return "", fmt.Errorf("missing %q", key)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%q must be a string", key)
	}
	s = strings.TrimSpace(s)
	if s == "" && required {
		return "", fmt.Errorf("%q is empty", key)
	}
	return s, nil
}

func stringArgDefault(args map[string]any, key, def string) string {
	v, err := stringArg(args, key, false)
	if err != nil || v == "" {
		return def
	}
	return v
}

func intArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return def
}

func truncateLine(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

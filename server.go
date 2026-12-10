package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed views/*.html
var viewsFS embed.FS

//go:embed public/*
var publicFS embed.FS

type Server struct {
	cfg        *Config
	configPath string
	modelName  string
	mu         sync.Mutex
	sessions   map[string]*WebSession
	nextID     int
	templates  *template.Template
	sessionDir string
	dev        bool
}

type WebSession struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Messages  []ChatLog `json:"messages"`
	Conv      *Session  `json:"conversation"`
}

type ChatLog struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	HTML    string `json:"html,omitempty"`
	Kind    string `json:"kind,omitempty"` // "tool" for tool activity
	Name    string `json:"name,omitempty"`
}

func runServe(args []string) error {
	addr := "127.0.0.1:7331"
	configPath := ""
	dev := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--addr", "-addr":
			if i+1 < len(args) {
				i++
				addr = args[i]
			}
		case "--config", "-config":
			if i+1 < len(args) {
				i++
				configPath = args[i]
			}
		case "--dev":
			dev = true
		default:
			if strings.HasPrefix(args[i], "--addr=") {
				addr = strings.TrimPrefix(args[i], "--addr=")
			} else if strings.HasPrefix(args[i], "--config=") {
				configPath = strings.TrimPrefix(args[i], "--config=")
			}
		}
	}

	loadInitialEnv()
	loadGlobalEnv()
	cfg, path, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	loadConfigDirEnv(path)

	modelName := cfg.DefaultModel
	if _, ok := cfg.Models[modelName]; !ok {
		return fmt.Errorf("unknown default model %q", modelName)
	}

	tmpl, err := parseTemplates(dev)
	if err != nil {
		return fmt.Errorf("parse templates: %w", err)
	}

	s := &Server{
		cfg:        cfg,
		configPath: path,
		modelName:  modelName,
		sessions:   map[string]*WebSession{},
		templates:  tmpl,
		sessionDir: defaultSessionDir(),
		dev:        dev,
	}
	s.loadSessionsFromDisk()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	mux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	mux.HandleFunc("POST /api/sessions/{id}/clear", s.handleClearSession)
	mux.HandleFunc("POST /api/sessions/{id}/chat", s.handleChat)
	if dev {
		mux.HandleFunc("GET /__dev_reload", s.handleDevReload)
	}

	if dev {
		mux.Handle("GET /public/", http.StripPrefix("/public/", withNoCacheHeaders(devPublicHandler())))
	} else {
		staticContent, err := fs.Sub(publicFS, "public")
		if err != nil {
			return fmt.Errorf("static fs: %w", err)
		}
		mux.Handle("GET /public/", http.StripPrefix("/public/", withNoCacheHeaders(http.FileServer(http.FS(staticContent)))))
	}

	fmt.Fprintf(os.Stderr, "Breeze web UI listening on http://%s\n", addr)
	fmt.Fprintf(os.Stderr, "Config: %s\n", path)

	httpSrv := &http.Server{Addr: addr, Handler: mux}

	if dev {
		fmt.Fprintln(os.Stderr, "Dev mode: serving assets from disk with live reload")
		stopTailwind, err := startTailwindWatch()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Tailwind watch not started: %v\n", err)
		} else if stopTailwind != nil {
			defer stopTailwind()
		}

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sigCh
			if stopTailwind != nil {
				stopTailwind()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(ctx)
		}()
	}

	err = httpSrv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func parseTemplates(dev bool) (*template.Template, error) {
	if dev {
		return template.ParseFiles("views/index.html")
	}
	return template.ParseFS(viewsFS, "views/*.html")
}

func withNoCacheHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func devPublicHandler() http.Handler {
	public := http.FileServer(http.Dir("public"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// In dev, prefer source JS so edits are visible without a copy step.
		if r.URL.Path == "/main.js" {
			if _, err := os.Stat("assets/js/main.js"); err == nil {
				http.ServeFile(w, r, "assets/js/main.js")
				return
			}
		}
		public.ServeHTTP(w, r)
	})
}

func startTailwindWatch() (func(), error) {
	bin := "./bin/tailwindcss"
	if _, err := os.Stat(bin); err != nil {
		return nil, fmt.Errorf("%s not found", bin)
	}
	if _, err := os.Stat("assets/css/style.css"); err != nil {
		return nil, fmt.Errorf("assets/css/style.css not found")
	}

	buildTailwind := func() error {
		cmd := exec.Command(bin, "-i", "./assets/css/style.css", "-o", "./public/style.css")
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}

	// Initial build so CSS exists immediately.
	if err := buildTailwind(); err != nil {
		return nil, fmt.Errorf("tailwind build: %w", err)
	}

	stopCh := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(stopCh) }) }

	// Watch source files ourselves (more reliable than tailwind --watch across environments).
	go func() {
		last := tailwindSourceSnapshot()
		ticker := time.NewTicker(700 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				cur := tailwindSourceSnapshot()
				if cur == last {
					continue
				}
				last = cur
				if err := buildTailwind(); err != nil {
					fmt.Fprintf(os.Stderr, "Tailwind rebuild failed: %v\n", err)
				}
			}
		}
	}()

	fmt.Fprintln(os.Stderr, "Tailwind: watching assets/ and views/ for CSS rebuilds")
	return stop, nil
}

func tailwindSourceSnapshot() string {
	h := sha256.New()
	for _, root := range []string{"assets/css", "assets/js", "views"} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch filepath.Ext(path) {
			case ".css", ".html", ".js":
			default:
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			fmt.Fprintln(h, path)
			h.Write(b)
			return nil
		})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func defaultSessionDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "breeze", "sessions")
}

func (s *Server) loadSessionsFromDisk() {
	if s.sessionDir == "" {
		return
	}
	entries, err := os.ReadDir(s.sessionDir)
	if err != nil {
		return
	}
	maxID := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.sessionDir, e.Name()))
		if err != nil {
			continue
		}
		var ws WebSession
		if err := json.Unmarshal(b, &ws); err != nil {
			continue
		}
		if ws.ID == "" {
			continue
		}
		if ws.Conv == nil {
			ws.Conv = &Session{System: s.cfg.SystemPrompt, MaxMessages: s.cfg.ContextMessages, MaxChars: s.cfg.ContextChars}
		}
		if ws.Messages == nil {
			ws.Messages = []ChatLog{}
		}
		s.sessions[ws.ID] = &ws
		var n int
		if _, err := fmt.Sscanf(ws.ID, "s%d", &n); err == nil && n > maxID {
			maxID = n
		}
	}
	s.nextID = maxID
}

func (s *Server) saveSession(ws *WebSession) {
	if s.sessionDir == "" || ws == nil {
		return
	}
	if err := os.MkdirAll(s.sessionDir, 0o700); err != nil {
		return
	}
	b, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		return
	}
	tmp := filepath.Join(s.sessionDir, ws.ID+".json.tmp")
	final := filepath.Join(s.sessionDir, ws.ID+".json")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, final)
}

func (s *Server) deleteSessionFile(id string) {
	if s.sessionDir == "" || id == "" {
		return
	}
	_ = os.Remove(filepath.Join(s.sessionDir, id+".json"))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	tmpl := s.templates
	if s.dev {
		var err error
		tmpl, err = parseTemplates(true)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	data := map[string]any{
		"Model":      s.modelName,
		"ConfigPath": s.configPath,
		"Dev":        s.dev,
	}
	if err := tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleDevReload(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	last := devSnapshot()
	fmt.Fprintf(w, "data: ready\n\n")
	flusher.Flush()

	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			cur := devSnapshot()
			if cur != last {
				last = cur
				fmt.Fprintf(w, "data: reload\n\n")
				flusher.Flush()
			}
		}
	}
}

func devSnapshot() string {
	h := sha256.New()
	for _, root := range []string{"views", "public", "assets"} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch filepath.Ext(path) {
			case ".html", ".css", ".js":
			default:
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			fmt.Fprintln(h, path)
			h.Write(b)
			return nil
		})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	modelName := s.modelName
	s.mu.Unlock()

	models := make([]map[string]any, 0, len(s.cfg.Models))
	for _, name := range s.cfg.ModelNames() {
		m := s.cfg.Models[name]
		models = append(models, map[string]any{
			"name":     name,
			"model":    m.Model,
			"provider": m.Provider,
			"current":  name == modelName,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default_model": s.cfg.DefaultModel,
		"current_model": modelName,
		"models":        models,
		"stream":        s.cfg.streamEnabled(),
		"tools_enabled": s.cfg.toolsEnabled(),
		"config_path":   s.configPath,
	})
}

func (ws *WebSession) withHTML() *WebSession {
	copy := *ws
	copy.Messages = make([]ChatLog, len(ws.Messages))
	for i, m := range ws.Messages {
		copy.Messages[i] = m
		if m.Role == "assistant" && m.Kind == "" && m.Content != "" {
			copy.Messages[i].HTML = renderMarkdownHTML(m.Content)
		}
	}
	return &copy
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*WebSession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		list = append(list, sess.withHTML())
	}
	sort.Slice(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model string `json:"model"`
		Title string `json:"title"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	s.mu.Lock()
	defer s.mu.Unlock()
	model := body.Model
	if model == "" {
		model = s.modelName
	}
	if _, ok := s.cfg.Models[model]; !ok {
		http.Error(w, "unknown model", http.StatusBadRequest)
		return
	}
	s.nextID++
	id := fmt.Sprintf("s%d", s.nextID)
	title := strings.TrimSpace(body.Title)
	if title == "" {
		title = "New chat"
	}
	now := time.Now()
	ws := &WebSession{
		ID:        id,
		Title:     title,
		Model:     model,
		CreatedAt: now,
		UpdatedAt: now,
		Messages:  []ChatLog{},
		Conv: &Session{
			System:      s.cfg.SystemPrompt,
			MaxMessages: s.cfg.ContextMessages,
			MaxChars:    s.cfg.ContextChars,
		},
	}
	s.sessions[id] = ws
	s.saveSession(ws)
	writeJSON(w, http.StatusCreated, ws.withHTML())
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ws := s.sessions[r.PathValue("id")]
	var out *WebSession
	if ws != nil {
		out = ws.withHTML()
	}
	s.mu.Unlock()
	if out == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	id := r.PathValue("id")
	delete(s.sessions, id)
	s.deleteSessionFile(id)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearSession(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ws := s.sessions[r.PathValue("id")]
	if ws != nil {
		ws.Conv.Clear()
		ws.Messages = nil
		ws.UpdatedAt = time.Now()
		s.saveSession(ws)
	}
	s.mu.Unlock()
	if ws == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

type chatRequest struct {
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	Stream *bool  `json:"stream,omitempty"`
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	ws := s.sessions[id]
	s.mu.Unlock()
	if ws == nil {
		http.NotFound(w, r)
		return
	}

	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}
	if len(prompt) > 20000 {
		http.Error(w, "prompt too long (max 20000 chars)", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	modelName := ws.Model
	if req.Model != "" {
		if _, ok := s.cfg.Models[req.Model]; !ok {
			s.mu.Unlock()
			http.Error(w, "unknown model", http.StatusBadRequest)
			return
		}
		modelName = req.Model
		ws.Model = modelName
	}
	ws.Messages = append(ws.Messages, ChatLog{Role: "user", Content: prompt})
	if ws.Title == "New chat" {
		ws.Title = truncate(prompt, 60)
	}
	ws.UpdatedAt = time.Now()
	sessionCopy := ws.Conv
	cfg := s.cfg
	s.saveSession(ws)
	s.mu.Unlock()

	model, err := resolveModel(r.Context(), cfg, modelName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	provider := newProvider(model.Provider, cfg.Providers[model.Provider])

	useStream := cfg.streamEnabled()
	if req.Stream != nil {
		useStream = *req.Stream
	}
	var tools []ToolDef
	var executor *ToolExecutor
	if cfg.toolsEnabled() {
		tools = toolDefinitions(cfg.webToolsEnabled(), cfg.webSearchEnabled())
		executor = newToolExecutor(cfg)
	}

	// SSE response.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	sendEvent := func(event string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
	}

	sendEvent("meta", map[string]any{"model": modelName, "resolved_model": model.Model})

	userMessage := Message{Role: "user", Content: prompt}
	base := sessionCopy.requestMessages(userMessage)

	// Stream via a writer that emits rendered HTML snapshots.
	sw := &sseWriter{send: func(html string) { sendEvent("render", map[string]any{"html": html}) }}
	content, toolMsgs, err := runChatWithEvents(r.Context(), provider, model, base, useStream, tools, executor, sw, sendEvent)
	if err != nil {
		sendEvent("error", map[string]any{"error": err.Error()})
		return
	}

	s.mu.Lock()
	for _, m := range toolMsgs {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			if strings.TrimSpace(m.Content) != "" {
				ws.Messages = append(ws.Messages, ChatLog{Role: "assistant", Content: m.Content})
			}
			names := []string{}
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Function.Name)
			}
			ws.Messages = append(ws.Messages, ChatLog{
				Role: "assistant",
				Kind: "tool_call",
				Name: strings.Join(names, ", "),
			})
			sessionCopy.AddMessage(m)
			continue
		}
		ws.Messages = append(ws.Messages, ChatLog{Role: m.Role, Content: m.Content, Kind: "tool", Name: m.Name})
		sessionCopy.AddMessage(m)
	}
	sessionCopy.Add("user", prompt)
	sessionCopy.Add("assistant", content)
	ws.Messages = append(ws.Messages, ChatLog{Role: "assistant", Content: content})
	ws.UpdatedAt = time.Now()
	s.saveSession(ws)
	s.mu.Unlock()

	sendEvent("done", map[string]any{"content": content})
}

type sseWriter struct {
	buf  strings.Builder
	send func(html string)
}

func (w *sseWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.buf.Write(p)
		w.send(renderMarkdownHTML(w.buf.String()))
	}
	return len(p), nil
}

func (w *sseWriter) Reset() {
	w.buf.Reset()
}

func runChatWithEvents(ctx context.Context, provider *Provider, model ModelConfig, messages []Message, stream bool, tools []ToolDef, executor *ToolExecutor, rawOut io.Writer, sendEvent func(string, any)) (string, []Message, error) {
	maxRounds := 12
	var extra []Message

	for round := 0; ; round++ {
		useTools := len(tools) > 0 && executor != nil && round < maxRounds
		var roundTools []ToolDef
		if useTools {
			roundTools = tools
		}
		roundStream := stream

		// Web UI wants raw markdown deltas (the browser renders them).
		result, err := provider.chat(ctx, model, messages, roundTools, roundStream, rawOut)
		if err != nil {
			if len(roundTools) > 0 && isToolUnsupportedError(err) {
				tools = nil
				roundTools = nil
				useTools = false
				result, err = provider.chat(ctx, model, messages, nil, stream, rawOut)
			}
			if err != nil {
				return "", nil, err
			}
		}

		if len(result.ToolCalls) == 0 || !useTools {
			return result.Content, extra, nil
		}

		// Intermediate assistant text (if any) was streamed to the client; clear it before tool execution/final answer.
		if sw, ok := rawOut.(*sseWriter); ok {
			sw.Reset()
		}
		sendEvent("reset", map[string]any{})

		assistantMsg := Message{Role: "assistant", Content: result.Content, ToolCalls: result.ToolCalls}
		messages = append(messages, assistantMsg)
		extra = append(extra, assistantMsg)

		for _, tc := range result.ToolCalls {
			name := tc.Function.Name
			args := tc.Function.Arguments
			sendEvent("tool", map[string]any{"name": name, "args": summarizeToolArgs(name, args)})
			toolResult := executor.Execute(ctx, name, args)
			toolMsg := Message{Role: "tool", ToolCallID: tc.ID, Name: name, Content: toolResult}
			messages = append(messages, toolMsg)
			extra = append(extra, toolMsg)
			sendEvent("tool_result", map[string]any{"name": name, "bytes": len(toolResult)})
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

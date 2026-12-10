package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chzyer/readline"
)

const version = "0.1.0"

var errPromptClear = errors.New("prompt cleared")

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "breeze: "+err.Error())
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		return runServe(os.Args[2:])
	}
	var (
		configPath   string
		modelName    string
		systemPrompt string
		prompt       string
		noStream     bool
		listModels   bool
		listRemote   bool
		remoteFilter string
		showVersion  bool
	)

	flags := flag.NewFlagSet("breeze", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.StringVar(&configPath, "config", "", "config file (default: ./breeze.json or user config dir)")
	flags.StringVar(&modelName, "model", "", "model alias to use")
	flags.StringVar(&systemPrompt, "system", "", "override the system prompt")
	flags.StringVar(&prompt, "p", "", "send one prompt and exit (use - to read stdin)")
	flags.BoolVar(&noStream, "no-stream", false, "disable streaming")
	flags.BoolVar(&listModels, "models", false, "list configured model aliases")
	flags.BoolVar(&listRemote, "remote", false, "list models available from the provider")
	flags.StringVar(&remoteFilter, "filter", "", "filter remote model IDs")
	flags.BoolVar(&showVersion, "version", false, "print the version")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: breeze [flags] [prompt]\n\nFlags:\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	if showVersion {
		fmt.Printf("breeze %s\n", version)
		return nil
	}

	loadInitialEnv()
	loadGlobalEnv()

	cfg, path, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	loadConfigDirEnv(path)

	if modelName == "" {
		modelName = cfg.DefaultModel
	}
	if _, ok := cfg.Models[modelName]; !ok {
		return fmt.Errorf("unknown model %q (available: %s)", modelName, strings.Join(cfg.ModelNames(), ", "))
	}

	if systemPrompt != "" {
		cfg.SystemPrompt = systemPrompt
	}

	if listModels {
		printConfiguredModels(cfg, path, modelName)
		return nil
	}
	if listRemote {
		model := cfg.Models[modelName]
		provider := newProvider(model.Provider, cfg.Providers[model.Provider])
		return printRemoteModels(context.Background(), provider, remoteFilter)
	}

	model, err := resolveModel(context.Background(), cfg, modelName)
	if err != nil {
		return err
	}
	provider := newProvider(model.Provider, cfg.Providers[model.Provider])

	if prompt == "" && flags.NArg() > 0 {
		prompt = strings.Join(flags.Args(), " ")
	}
	if prompt == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read prompt from stdin: %w", err)
		}
		prompt = strings.TrimSpace(string(data))
	}

	session := &Session{
		System:      cfg.SystemPrompt,
		MaxMessages: cfg.ContextMessages,
		MaxChars:    cfg.ContextChars,
	}
	stream := cfg.streamEnabled() && !noStream
	var tools []ToolDef
	var executor *ToolExecutor
	if cfg.toolsEnabled() {
		tools = toolDefinitions(cfg.webToolsEnabled(), cfg.webSearchEnabled())
		executor = newToolExecutor(cfg)
	}

	if prompt != "" {
		return oneShot(provider, model, session, prompt, stream, tools, executor)
	}
	return repl(cfg, path, modelName, session, stream, tools, executor)
}

func resolveModel(ctx context.Context, cfg *Config, alias string) (ModelConfig, error) {
	model, ok := cfg.Models[alias]
	if !ok {
		return ModelConfig{}, fmt.Errorf("unknown model %q (available: %s)", alias, strings.Join(cfg.ModelNames(), ", "))
	}
	if !strings.EqualFold(strings.TrimSpace(model.Model), "auto") {
		return model, nil
	}

	provider := newProvider(model.Provider, cfg.Providers[model.Provider])
	discoverCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	discovered, err := provider.discoverModel(discoverCtx, cfg.AutoModelPreferences)
	if err != nil {
		return ModelConfig{}, fmt.Errorf("auto model discovery via %s failed: %w (use -model with one of: %s)", model.Provider, err, strings.Join(cfg.ModelNames(), ", "))
	}

	model.Model = discovered.ID
	cfg.Models[alias] = model
	return model, nil
}

func oneShot(provider *Provider, model ModelConfig, session *Session, prompt string, stream bool, tools []ToolDef, executor *ToolExecutor) error {
	userMessage := Message{Role: "user", Content: prompt}
	base := session.requestMessages(userMessage)
	content, toolMsgs, err := runChat(context.Background(), provider, model, base, stream, tools, executor, os.Stdout)
	if err != nil {
		return err
	}
	session.Add("user", prompt)
	for _, m := range toolMsgs {
		session.AddMessage(m)
	}
	session.Add("assistant", content)
	return nil
}

func runChat(ctx context.Context, provider *Provider, model ModelConfig, messages []Message, stream bool, tools []ToolDef, executor *ToolExecutor, rawOut io.Writer) (string, []Message, error) {
	maxRounds := 12
	var extra []Message

	for round := 0; ; round++ {
		useTools := len(tools) > 0 && executor != nil && round < maxRounds
		var roundTools []ToolDef
		if useTools {
			roundTools = tools
		}
		// Stream when requested. The stream reader accumulates tool calls too, so
		// tool-using rounds still work; any partial text emitted before tool calls is
		// shown to the user, which provides useful progress feedback.
		roundStream := stream

		out := newMarkdownWriter(rawOut)
		result, err := provider.chat(ctx, model, messages, roundTools, roundStream, out)
		out.Close()
		if err != nil {
			// Some models/endpoints don't support tools; retry once without them.
			if len(roundTools) > 0 && isToolUnsupportedError(err) {
				tools = nil
				roundTools = nil
				useTools = false
				out2 := newMarkdownWriter(rawOut)
				result, err = provider.chat(ctx, model, messages, nil, stream, out2)
				out2.Close()
			}
			if err != nil {
				return "", nil, err
			}
		}

		if len(result.ToolCalls) == 0 || !useTools {
			return result.Content, extra, nil
		}

		// Assistant message that requested tool calls.
		assistantMsg := Message{Role: "assistant", Content: result.Content, ToolCalls: result.ToolCalls}
		messages = append(messages, assistantMsg)
		extra = append(extra, assistantMsg)

		for _, tc := range result.ToolCalls {
			name := tc.Function.Name
			args := tc.Function.Arguments
			fmt.Fprintf(os.Stderr, "→ %s %s\n", name, summarizeToolArgs(name, args))
			toolResult := executor.Execute(ctx, name, args)
			toolMsg := Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       name,
				Content:    toolResult,
			}
			messages = append(messages, toolMsg)
			extra = append(extra, toolMsg)
		}
		// Next round may produce the final answer.
	}
}

func isToolUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"tool", "function call", "unsupported", "unknown parameter", "not supported", "invalid parameter"} {
		if strings.Contains(msg, needle) {
			// Avoid false positives on generic "invalid parameter" from unrelated errors by
			// requiring a tool-ish hint too.
			if strings.Contains(msg, "tool") || strings.Contains(msg, "function") {
				return true
			}
		}
	}
	return false
}

func summarizeToolArgs(name, args string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return ""
	}
	switch name {
	case "read_file":
		path, _ := m["path"].(string)
		return path
	case "list_files":
		path, _ := m["path"].(string)
		if path == "" {
			path = "."
		}
		pattern, _ := m["pattern"].(string)
		if pattern != "" {
			return path + " (" + pattern + ")"
		}
		return path
	case "search_files":
		query, _ := m["query"].(string)
		path, _ := m["path"].(string)
		if path == "" || path == "." {
			return fmt.Sprintf("%q", query)
		}
		return fmt.Sprintf("%q in %s", query, path)
	default:
		return truncate(args, 120)
	}
}

func repl(cfg *Config, configPath, modelName string, session *Session, stream bool, tools []ToolDef, executor *ToolExecutor) error {
	printBanner(cfg, configPath, modelName, stream)

	if !readline.IsTerminal(int(os.Stdin.Fd())) {
		return replPlain(cfg, session, &modelName, stream, tools, executor)
	}
	return replInteractive(cfg, session, &modelName, stream, tools, executor)
}

func replInteractive(cfg *Config, session *Session, modelName *string, stream bool, tools []ToolDef, executor *ToolExecutor) error {
	input := newShiftEnterReader(os.Stdin)
	rl, err := readline.NewEx(&readline.Config{
		Prompt:            "> ",
		HistoryFile:       historyFile(),
		HistoryLimit:      1000,
		HistorySearchFold: true,
		AutoComplete:      newCompleter(cfg),
		InterruptPrompt:   "^C",
		EOFPrompt:         "exit",
		Stdin:             input,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: line editor unavailable: "+err.Error())
		return replPlain(cfg, session, modelName, stream, tools, executor)
	}
	defer rl.Close()

	for {
		line, err := rl.Readline()
		if input.takeClearAll() {
			erasePromptLines(1)
			continue
		}
		if err == readline.ErrInterrupt {
			continue
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		line, err = readMultilineContinuation(rl, input, line)
		if err == errPromptClear {
			continue
		}
		if err == readline.ErrInterrupt {
			continue
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		exit, err := processLine(cfg, session, modelName, stream, tools, executor, line)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error: "+err.Error())
		}
		if exit {
			return nil
		}
	}
}

func readMultilineContinuation(rl *readline.Instance, input *shiftEnterReader, line string) (string, error) {
	lines := []string{line}
	for strings.HasSuffix(strings.TrimRight(lines[len(lines)-1], " \t"), "\\") {
		current := lines[len(lines)-1]
		trimmedRight := strings.TrimRight(current, " \t")
		lines[len(lines)-1] = strings.TrimSuffix(trimmedRight, "\\")
		rl.SetPrompt("... ")
		next, err := rl.Readline()
		rl.SetPrompt("> ")
		if input.takeClearAll() {
			erasePromptLines(len(lines) + 1)
			return "", errPromptClear
		}
		if err != nil {
			return "", err
		}
		lines = append(lines, next)
	}
	return strings.Join(lines, "\n"), nil
}

// erasePromptLines clears the prompt rows currently displayed by readline and
// leaves the cursor at the first of those rows, ready for a fresh prompt.
func erasePromptLines(count int) {
	if count < 1 {
		count = 1
	}
	fmt.Fprintf(os.Stdout, "\033[%dA\r\033[J", count)
}

// replPlain is used when stdin is not a terminal, so piped input still works.
func replPlain(cfg *Config, session *Session, modelName *string, stream bool, tools []ToolDef, executor *ToolExecutor) error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)

	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			fmt.Println()
			return scanner.Err()
		}

		exit, err := processLine(cfg, session, modelName, stream, tools, executor, scanner.Text())
		if err != nil {
			fmt.Fprintln(os.Stderr, "error: "+err.Error())
		}
		if exit {
			fmt.Println()
			return nil
		}
	}
}

func processLine(cfg *Config, session *Session, modelName *string, stream bool, tools []ToolDef, executor *ToolExecutor, line string) (bool, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return false, nil
	}

	if strings.HasPrefix(line, "/") {
		return handleCommand(cfg, session, modelName, stream, line)
	}

	model := cfg.Models[*modelName]
	provider := newProvider(model.Provider, cfg.Providers[model.Provider])

	userMessage := Message{Role: "user", Content: line}
	base := session.requestMessages(userMessage)
	fmt.Println()
	content, toolMsgs, err := runChat(context.Background(), provider, model, base, stream, tools, executor, os.Stdout)
	if err != nil {
		return false, err
	}
	session.Add("user", line)
	for _, m := range toolMsgs {
		session.AddMessage(m)
	}
	session.Add("assistant", content)
	fmt.Println()
	return false, nil
}

func historyFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(dir, "breeze")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return filepath.Join(dir, "history")
}

func handleCommand(cfg *Config, session *Session, modelName *string, stream bool, line string) (bool, error) {
	fields := strings.Fields(line)
	command := strings.ToLower(fields[0])
	args := fields[1:]

	switch command {
	case "/help", "/?":
		printHelp()
	case "/exit", "/quit":
		return true, nil
	case "/clear":
		session.Clear()
		fmt.Println("Conversation cleared.")
	case "/compact":
		before := len(session.Messages)
		session.ForceCompact()
		fmt.Printf("Conversation compacted (%d -> %d messages).\n", before, len(session.Messages))
	case "/model":
		if len(args) == 0 {
			model := cfg.Models[*modelName]
			fmt.Printf("%s (%s)\n", *modelName, model.Model)
			return false, nil
		}
		alias := args[0]
		model, err := resolveModel(context.Background(), cfg, alias)
		if err != nil {
			return false, err
		}
		*modelName = alias
		fmt.Printf("Model: %s (%s, %s)\n", alias, model.Model, model.Provider)
	case "/models":
		printConfiguredModels(cfg, "", *modelName)
	case "/remote":
		model := cfg.Models[*modelName]
		provider := newProvider(model.Provider, cfg.Providers[model.Provider])
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := printRemoteModels(ctx, provider, strings.Join(args, " ")); err != nil {
			return false, err
		}
	case "/system":
		rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		switch {
		case rest == "":
			if session.System == "" {
				fmt.Println("(empty)")
			} else {
				fmt.Println(session.System)
			}
		case strings.EqualFold(rest, "reset"):
			session.System = cfg.SystemPrompt
			fmt.Println("System prompt reset.")
		case strings.EqualFold(rest, "clear"):
			session.System = ""
			fmt.Println("System prompt cleared.")
		default:
			session.System = rest
			fmt.Println("System prompt updated.")
		}
	case "/info":
		model := cfg.Models[*modelName]
		providerConfig := cfg.Providers[model.Provider]
		provider := newProvider(model.Provider, providerConfig)
		fmt.Printf("model:    %s (%s)\n", *modelName, model.Model)
		fmt.Printf("provider: %s\n", model.Provider)
		fmt.Printf("endpoint: %s\n", strings.TrimRight(providerConfig.BaseURL, "/"))
		fmt.Printf("auth:     %s\n", provider.authStatus())
		maxMessages, maxChars := session.limits()
		fmt.Printf("context:  %d/%d msgs, %d/%d chars\n", len(session.Messages), maxMessages, messageChars(session.Messages), maxChars)
		fmt.Printf("stream:   %t\n", stream)
	default:
		return false, fmt.Errorf("unknown command %q (type /help)", fields[0])
	}
	return false, nil
}

func printBanner(cfg *Config, configPath, modelName string, stream bool) {
	model := cfg.Models[modelName]
	fmt.Printf("Breeze %s | model: %s (%s)\n", version, modelName, model.Model)
	fmt.Printf("config: %s | stream: %t\n", configPath, stream)
	fmt.Println("Type /help for commands, /exit to quit.")
}

func printHelp() {
	fmt.Print(`Commands:
  /help             show this help
  /models           list configured model aliases
  /model [alias]    show or switch the current model
  /remote [filter]  list models available from the current provider
  /system [text]    show or set the system prompt (reset|clear)
  /clear            clear the conversation
  /compact          trim old messages from the conversation
  /info             show current settings
  /exit             quit

Tips:
  Enter submits. Shift+Enter or Ctrl+J continues on a new line.
  Esc Esc clears the entire prompt, including continuation lines.
  End a line with \ to continue. Up/Down history, Ctrl-R searches, Tab completes.
`)
}

func printConfiguredModels(cfg *Config, configPath, current string) {
	if configPath != "" {
		fmt.Printf("config: %s\n", configPath)
	}
	fmt.Printf("default: %s\n\n", cfg.DefaultModel)

	for _, name := range cfg.ModelNames() {
		model := cfg.Models[name]
		marker := " "
		if name == current {
			marker = "*"
		}
		fmt.Printf("%s %-14s %-48s %s\n", marker, name, model.Model, model.Provider)
	}
}

func printRemoteModels(ctx context.Context, provider *Provider, filter string) error {
	models, err := provider.listModels(ctx, filter)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		fmt.Println("No models found.")
		return nil
	}
	for _, model := range models {
		details := []string{}
		if model.ContextWindow > 0 {
			details = append(details, fmt.Sprintf("context=%d", model.ContextWindow))
		}
		if model.SupportsTools {
			details = append(details, "tools")
		}
		if len(details) > 0 {
			fmt.Printf("%-56s %s\n", model.ID, strings.Join(details, " "))
		} else {
			fmt.Println(model.ID)
		}
	}
	return nil
}

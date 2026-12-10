package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Config is the on-disk configuration. Providers are OpenAI-compatible endpoints
// and models are named aliases that point at a provider + model ID.
type Config struct {
	DefaultModel         string                    `json:"default_model"`
	SystemPrompt         string                    `json:"system_prompt"`
	Stream               *bool                     `json:"stream,omitempty"`
	AutoModelPreferences []string                  `json:"auto_model_preferences,omitempty"`
	ContextMessages      int                       `json:"context_messages,omitempty"`
	ContextChars         int                       `json:"context_chars,omitempty"`
	Providers            map[string]ProviderConfig `json:"providers"`
	Models               map[string]ModelConfig    `json:"models"`
	Tools                ToolsConfig               `json:"tools,omitempty"`
}

type ToolsConfig struct {
	Enabled            *bool    `json:"enabled,omitempty"`
	WebEnabled         *bool    `json:"web_enabled,omitempty"`
	WebSearchEnabled   *bool    `json:"web_search_enabled,omitempty"`
	WebSearchBaseURL   string   `json:"web_search_base_url,omitempty"`
	WebSearchAPIKey    string   `json:"web_search_api_key,omitempty"`
	WebSearchAPIKeyEnv string   `json:"web_search_api_key_env,omitempty"`
	Workspace          string   `json:"workspace,omitempty"`
	SafeFolders        []string `json:"safe_folders,omitempty"`
	MaxRounds          int      `json:"max_rounds,omitempty"`
	MaxResultBytes     int      `json:"max_result_bytes,omitempty"`
	Ignore             []string `json:"ignore,omitempty"`
}

type ProviderConfig struct {
	Type       string            `json:"type,omitempty"`
	BaseURL    string            `json:"base_url"`
	APIKey     string            `json:"api_key,omitempty"`
	APIKeyEnv  string            `json:"api_key_env,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	ChatPath   string            `json:"chat_path,omitempty"`
	ModelsPath string            `json:"models_path,omitempty"`
}

type ModelConfig struct {
	Provider    string         `json:"provider"`
	Model       string         `json:"model"`
	Temperature *float64       `json:"temperature,omitempty"`
	TopP        *float64       `json:"top_p,omitempty"`
	MaxTokens   *int           `json:"max_tokens,omitempty"`
	ExtraBody   map[string]any `json:"extra_body,omitempty"`
}

func loadConfig(explicitPath string) (*Config, string, error) {
	path, err := resolveConfigPath(explicitPath)
	if err != nil {
		return nil, "", err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, path, fmt.Errorf("read config %s: %w", path, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, path, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, path, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, path, nil
}

func resolveConfigPath(explicitPath string) (string, error) {
	if explicitPath != "" {
		return explicitPath, nil
	}
	if envPath := os.Getenv("BREEZE_CONFIG"); envPath != "" {
		return envPath, nil
	}

	candidates := []string{"breeze.json"}
	if dir, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(dir, "breeze", "config.json"))
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}

	// No config found: bootstrap a global config so the symlinked binary works from any directory.
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no config found (looked for breeze.json and the user config dir); create breeze.json or pass -config")
	}
	configDir := filepath.Join(dir, "breeze")
	configPath := filepath.Join(configDir, "config.json")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", fmt.Errorf("no config found; could not create %s: %w", configDir, err)
	}
	if err := os.WriteFile(configPath, []byte(defaultConfigJSON()), 0o600); err != nil {
		return "", fmt.Errorf("no config found; could not create %s: %w", configPath, err)
	}
	fmt.Fprintf(os.Stderr, "Created default config at %s\n", configPath)
	fmt.Fprintln(os.Stderr, "Set NVIDIA_API_KEY (or edit the config) before chatting.")
	return configPath, nil
}

func defaultConfigJSON() string {
	return `{
  "default_model": "auto",
  "system_prompt": "You are Breeze, a friendly, thoughtful terminal assistant. Be warm, collaborative, and clear. Give direct, helpful answers with brief reasoning when useful, and ask a clarifying question when the request is ambiguous. Use Markdown when it improves readability.",
  "stream": true,
  "auto_model_preferences": [
    "nvidia/nemotron-3-super-120b-a12b",
    "nvidia/nemotron-3.5-super-vl-120b-a12b",
    "nvidia/nemotron-3.5-lightning-30b-a3b",
    "nvidia/nemotron-3-ultra-550b-a55b"
  ],
  "context_messages": 40,
  "context_chars": 120000,
  "tools": {
    "enabled": true,
    "web_enabled": false,
    "web_search_enabled": false,
    "web_search_base_url": "https://api.search.tinyfish.ai",
    "web_search_api_key_env": "TINYFISH_API_KEY",
    "workspace": ".",
    "max_rounds": 12,
    "max_result_bytes": 32768
  },
  "providers": {
    "nvidia": {
      "type": "openai",
      "base_url": "https://integrate.api.nvidia.com/v1",
      "api_key_env": "NVIDIA_API_KEY"
    }
  },
  "models": {
    "auto": {
      "provider": "nvidia",
      "model": "auto",
      "temperature": 0.6,
      "max_tokens": 8192
    },
    "lightning": {
      "provider": "nvidia",
      "model": "nvidia/nemotron-3.5-lightning-30b-a3b",
      "temperature": 0.6,
      "max_tokens": 4096
    },
    "nemotron": {
      "provider": "nvidia",
      "model": "nvidia/nemotron-3-ultra-550b-a55b",
      "temperature": 0.6,
      "max_tokens": 8192
    },
    "kimi": {
      "provider": "nvidia",
      "model": "moonshotai/kimi-k3.1-pro",
      "temperature": 0.6,
      "max_tokens": 8192
    },
    "glm": {
      "provider": "nvidia",
      "model": "z-ai/glm-5.3-flash",
      "temperature": 0.6,
      "max_tokens": 8192
    },
    "minimax": {
      "provider": "nvidia",
      "model": "minimaxai/minimax-m3.1-flash",
      "temperature": 0.6,
      "max_tokens": 8192
    }
  }
}
`
}

func (c *Config) validate() error {
	if len(c.Models) == 0 {
		return fmt.Errorf("at least one model alias is required in \"models\"")
	}
	if len(c.Providers) == 0 {
		return fmt.Errorf("at least one provider is required in \"providers\"")
	}
	if c.DefaultModel == "" {
		names := c.ModelNames()
		c.DefaultModel = names[0]
	}
	if _, ok := c.Models[c.DefaultModel]; !ok {
		return fmt.Errorf("default_model %q is not defined in models", c.DefaultModel)
	}

	for name, model := range c.Models {
		if model.Provider == "" {
			return fmt.Errorf("model %q has no provider", name)
		}
		if model.Model == "" {
			return fmt.Errorf("model %q has no model ID", name)
		}
		provider, ok := c.Providers[model.Provider]
		if !ok {
			return fmt.Errorf("model %q references unknown provider %q", name, model.Provider)
		}
		if provider.BaseURL == "" {
			return fmt.Errorf("provider %q has no base_url", model.Provider)
		}
		if provider.Type != "" && provider.Type != "openai" {
			return fmt.Errorf("provider %q has unsupported type %q (only \"openai\" is supported)", model.Provider, provider.Type)
		}
	}
	return nil
}

func (c *Config) ModelNames() []string {
	names := make([]string, 0, len(c.Models))
	for name := range c.Models {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) streamEnabled() bool {
	return c.Stream == nil || *c.Stream
}

func (c *Config) toolsEnabled() bool {
	return c.Tools.Enabled == nil || *c.Tools.Enabled
}

func (c *Config) webToolsEnabled() bool {
	return c.Tools.WebEnabled != nil && *c.Tools.WebEnabled
}

func (c *Config) webSearchEnabled() bool {
	return c.Tools.WebSearchEnabled != nil && *c.Tools.WebSearchEnabled
}

func (c *Config) webSearchBaseURL() string {
	if strings.TrimSpace(c.Tools.WebSearchBaseURL) == "" {
		return "https://api.search.tinyfish.ai"
	}
	return strings.TrimRight(strings.TrimSpace(c.Tools.WebSearchBaseURL), "/")
}

func (c *Config) webSearchAPIKey() string {
	if c.Tools.WebSearchAPIKey != "" {
		return c.Tools.WebSearchAPIKey
	}
	env := c.Tools.WebSearchAPIKeyEnv
	if env == "" {
		env = "TINYFISH_API_KEY"
	}
	return os.Getenv(env)
}

func (c *Config) toolsWorkspace() string {
	if strings.TrimSpace(c.Tools.Workspace) == "" {
		return "."
	}
	return c.Tools.Workspace
}

func (c *Config) toolsMaxRounds() int {
	if c.Tools.MaxRounds <= 0 {
		return 12
	}
	return c.Tools.MaxRounds
}

func (c *Config) toolsMaxResultBytes() int {
	if c.Tools.MaxResultBytes <= 0 {
		return 32768
	}
	return c.Tools.MaxResultBytes
}

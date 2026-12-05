package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type ToolCall struct {
	Index    int          `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type ToolDef struct {
	Type     string      `json:"type"`
	Function ToolFuncDef `json:"function"`
}

type ToolFuncDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type Provider struct {
	name   string
	config ProviderConfig
	client *http.Client
}

func newProvider(name string, config ProviderConfig) *Provider {
	return &Provider{
		name:   name,
		config: config,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ResponseHeaderTimeout: 90 * time.Second,
			},
		},
	}
}

type ChatResult struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
}

func (p *Provider) chat(ctx context.Context, model ModelConfig, messages []Message, tools []ToolDef, stream bool, out io.Writer) (ChatResult, error) {
	payload := make(map[string]any, len(model.ExtraBody)+10)
	for key, value := range model.ExtraBody {
		payload[key] = value
	}
	payload["model"] = model.Model
	payload["messages"] = messages
	payload["stream"] = stream
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	if model.Temperature != nil {
		payload["temperature"] = *model.Temperature
	}
	if model.TopP != nil {
		payload["top_p"] = *model.TopP
	}
	if model.MaxTokens != nil {
		payload["max_tokens"] = *model.MaxTokens
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ChatResult{}, fmt.Errorf("encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint(p.config.ChatPath, "/chat/completions"), bytes.NewReader(body))
	if err != nil {
		return ChatResult{}, fmt.Errorf("create request: %w", err)
	}
	if err := p.setHeaders(req, true, stream); err != nil {
		return ChatResult{}, err
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return ChatResult{}, fmt.Errorf("%s request failed: %w", p.name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ChatResult{}, responseError(resp)
	}

	if stream {
		return p.readStream(resp.Body, out)
	}
	return p.readResponse(resp.Body, out)
}

func (p *Provider) readResponse(body io.Reader, out io.Writer) (ChatResult, error) {
	data, err := io.ReadAll(io.LimitReader(body, 32<<20))
	if err != nil {
		return ChatResult{}, fmt.Errorf("read response: %w", err)
	}

	var response struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string     `json:"content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Error *apiError `json:"error"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return ChatResult{}, fmt.Errorf("decode response: %w (%s)", err, truncate(string(data), 500))
	}
	if response.Error != nil && response.Error.Message != "" {
		return ChatResult{}, fmt.Errorf("%s: %s", p.name, response.Error.Message)
	}
	if len(response.Choices) == 0 {
		return ChatResult{}, fmt.Errorf("%s returned no choices: %s", p.name, truncate(string(data), 500))
	}

	msg := response.Choices[0].Message
	content := msg.Content
	if len(msg.ToolCalls) == 0 && content != "" {
		fmt.Fprintln(out, content)
	}
	return ChatResult{
		Content:      content,
		ToolCalls:    msg.ToolCalls,
		FinishReason: response.Choices[0].FinishReason,
	}, nil
}

type streamChunk struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content          string     `json:"content"`
			ReasoningContent string     `json:"reasoning_content"`
			ToolCalls        []ToolCall `json:"tool_calls"`
		} `json:"delta"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *apiError `json:"error"`
}

func (p *Provider) readStream(body io.Reader, out io.Writer) (ChatResult, error) {
	reader := bufio.NewReader(body)
	var content strings.Builder
	toolCalls := map[int]*ToolCall{}
	toolOrder := []int{}
	finishReason := ""

	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")

		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				break
			}
			if data != "" {
				var chunk streamChunk
				if err := json.Unmarshal([]byte(data), &chunk); err != nil {
					return ChatResult{Content: content.String()}, fmt.Errorf("decode stream chunk: %w", err)
				}
				if chunk.Error != nil && chunk.Error.Message != "" {
					return ChatResult{Content: content.String()}, fmt.Errorf("%s: %s", p.name, chunk.Error.Message)
				}
				for _, choice := range chunk.Choices {
					if choice.FinishReason != "" {
						finishReason = choice.FinishReason
					}
					part := choice.Delta.Content
					if part == "" {
						part = choice.Message.Content
					}
					if part != "" {
						content.WriteString(part)
						fmt.Fprint(out, part)
					}
					for _, tc := range choice.Delta.ToolCalls {
						idx := tc.Index
						existing, ok := toolCalls[idx]
						if !ok {
							copy := tc
							if copy.Type == "" {
								copy.Type = "function"
							}
							toolCalls[idx] = &copy
							toolOrder = append(toolOrder, idx)
							continue
						}
						if tc.ID != "" {
							existing.ID = tc.ID
						}
						if tc.Type != "" {
							existing.Type = tc.Type
						}
						if tc.Function.Name != "" {
							existing.Function.Name += tc.Function.Name
						}
						if tc.Function.Arguments != "" {
							existing.Function.Arguments += tc.Function.Arguments
						}
					}
				}
			}
		}

		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return ChatResult{Content: content.String()}, fmt.Errorf("read stream: %w", readErr)
		}
	}

	if content.Len() > 0 {
		fmt.Fprintln(out)
	}
	result := ChatResult{Content: content.String(), FinishReason: finishReason}
	if len(toolCalls) > 0 {
		// preserve order of first appearance
		seen := map[int]bool{}
		for _, idx := range toolOrder {
			if seen[idx] {
				continue
			}
			seen[idx] = true
			result.ToolCalls = append(result.ToolCalls, *toolCalls[idx])
		}
		// In case indexes were not sequentially seen in order, fallback.
		if len(result.ToolCalls) == 0 {
			for _, tc := range toolCalls {
				result.ToolCalls = append(result.ToolCalls, *tc)
			}
		}
	}
	return result, nil
}

type remoteModel struct {
	ID            string `json:"id"`
	OwnedBy       string `json:"owned_by"`
	ContextWindow int    `json:"context_window"`
	SupportsTools bool   `json:"supports_tools"`
}

func (p *Provider) listModels(ctx context.Context, filter string) ([]remoteModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint(p.config.ModelsPath, "/models"), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if err := p.setHeaders(req, false, false); err != nil {
		return nil, err
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", p.name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, responseError(resp)
	}

	var listing struct {
		Data []remoteModel `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&listing); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}

	filter = strings.ToLower(strings.TrimSpace(filter))
	models := listing.Data[:0]
	for _, model := range listing.Data {
		if filter == "" || strings.Contains(strings.ToLower(model.ID), filter) {
			models = append(models, model)
		}
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// discoverModel picks a live chat model from the provider. Explicit preferences
// win when present; otherwise a small heuristic prefers current instruct/chat
// models and avoids embedding, safety, translation, and retrieval models.
func (p *Provider) discoverModel(ctx context.Context, preferred []string) (remoteModel, error) {
	models, err := p.listModels(ctx, "")
	if err != nil {
		return remoteModel{}, err
	}
	if len(models) == 0 {
		return remoteModel{}, fmt.Errorf("%s returned no models", p.name)
	}

	byID := make(map[string]remoteModel, len(models))
	for _, model := range models {
		byID[model.ID] = model
	}
	for _, id := range preferred {
		if model, ok := byID[id]; ok {
			return model, nil
		}
	}

	candidates := make([]remoteModel, 0, len(models))
	for _, model := range models {
		if isChatModel(model.ID) {
			candidates = append(candidates, model)
		}
	}
	if len(candidates) == 0 {
		candidates = models
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := modelScore(candidates[i]), modelScore(candidates[j])
		if left != right {
			return left > right
		}
		return candidates[i].ID < candidates[j].ID
	})
	return candidates[0], nil
}

func isChatModel(id string) bool {
	id = strings.ToLower(id)
	excluded := []string{
		"embed", "rerank", "retriev", "guard", "safety", "topic-control",
		"translate", "detector", "pii", "clip", "reward", "parsing",
		"riva", "deplot",
	}
	for _, token := range excluded {
		if strings.Contains(id, token) {
			return false
		}
	}
	return true
}

func modelScore(model remoteModel) int {
	id := strings.ToLower(model.ID)
	score := 0
	if model.SupportsTools {
		score += 5
	}
	for _, token := range []string{"instruct", "chat"} {
		if strings.Contains(id, token) {
			score += 4
			break
		}
	}
	if strings.Contains(id, "nemotron") {
		score += 3
	}
	if strings.Contains(id, "super") {
		score += 2
	}
	for _, token := range []string{"lightning", "flash", "nano", "bolt"} {
		if strings.Contains(id, token) {
			score += 2
			break
		}
	}
	if strings.Contains(id, "vl") || strings.Contains(id, "vision") {
		score -= 3
	}
	return score
}

func (p *Provider) endpoint(configuredPath, defaultPath string) string {
	path := configuredPath
	if path == "" {
		path = defaultPath
	}
	return strings.TrimRight(p.config.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
}

func (p *Provider) setHeaders(req *http.Request, requireKey, stream bool) error {
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "breeze/"+version)

	for key, value := range p.config.Headers {
		req.Header.Set(key, value)
	}

	apiKey, err := p.apiKey(requireKey)
	if err != nil {
		return err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	return nil
}

func (p *Provider) authStatus() string {
	if p.config.APIKey != "" {
		return "api_key (set)"
	}
	if p.config.APIKeyEnv == "" {
		return "none"
	}
	if os.Getenv(p.config.APIKeyEnv) != "" {
		return p.config.APIKeyEnv + " (set)"
	}
	return p.config.APIKeyEnv + " (not set)"
}

func (p *Provider) apiKey(required bool) (string, error) {
	if p.config.APIKey != "" {
		return p.config.APIKey, nil
	}
	if p.config.APIKeyEnv != "" {
		value := os.Getenv(p.config.APIKeyEnv)
		if value != "" {
			return value, nil
		}
		if required {
			return "", fmt.Errorf("environment variable %s is not set", p.config.APIKeyEnv)
		}
	}
	return "", nil
}

type apiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Detail  string `json:"detail"`
	Title   string `json:"title"`
}

func responseError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	text := strings.TrimSpace(string(data))

	var wrapper struct {
		Error   *apiError `json:"error"`
		Message string    `json:"message"`
		Detail  string    `json:"detail"`
		Title   string    `json:"title"`
	}
	if json.Unmarshal(data, &wrapper) == nil {
		switch {
		case wrapper.Error != nil && wrapper.Error.Message != "":
			text = wrapper.Error.Message
		case wrapper.Error != nil && wrapper.Error.Detail != "":
			text = wrapper.Error.Detail
		case wrapper.Message != "":
			text = wrapper.Message
		case wrapper.Detail != "":
			text = wrapper.Detail
		case wrapper.Title != "":
			text = wrapper.Title
		}
	}
	if text == "" {
		text = http.StatusText(resp.StatusCode)
	}
	return fmt.Errorf("HTTP %s: %s", resp.Status, truncate(text, 1000))
}

func truncate(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

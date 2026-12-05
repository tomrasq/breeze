package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderChatStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := newProvider("test", ProviderConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "test-key",
	})
	var out bytes.Buffer
	result, err := provider.chat(
		context.Background(),
		ModelConfig{Provider: "test", Model: "test-model"},
		[]Message{{Role: "user", Content: "hi"}},
		nil,
		true,
		&out,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "hello" {
		t.Fatalf("content = %q", result.Content)
	}
	if out.String() != "hello\n" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestProviderChatNonStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"world"}}]}`)
	}))
	defer server.Close()

	provider := newProvider("test", ProviderConfig{
		BaseURL: server.URL,
		APIKey:  "test-key",
	})
	var out bytes.Buffer
	result, err := provider.chat(
		context.Background(),
		ModelConfig{Provider: "test", Model: "test-model"},
		[]Message{{Role: "user", Content: "hi"}},
		nil,
		false,
		&out,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "world" {
		t.Fatalf("content = %q", result.Content)
	}
	if out.String() != "world\n" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestProviderErrorResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid key"}}`)
	}))
	defer server.Close()

	provider := newProvider("test", ProviderConfig{BaseURL: server.URL})
	_, err := provider.chat(
		context.Background(),
		ModelConfig{Provider: "test", Model: "test-model"},
		[]Message{{Role: "user", Content: "hi"}},
		nil,
		false,
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "invalid key") {
		t.Fatalf("error = %v", err)
	}
}

func TestDiscoverModelUsesPreferences(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
			{"id":"test/embed-model"},
			{"id":"test/lightning-instruct"},
			{"id":"test/super-vl"}
		]}`)
	}))
	defer server.Close()

	provider := newProvider("test", ProviderConfig{BaseURL: server.URL})
	model, err := provider.discoverModel(context.Background(), []string{"test/missing", "test/super-vl"})
	if err != nil {
		t.Fatal(err)
	}
	if model.ID != "test/super-vl" {
		t.Fatalf("model = %q", model.ID)
	}
}

func TestDiscoverModelSkipsNonChatModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
			{"id":"test/embed-model"},
			{"id":"test/content-safety"},
			{"id":"test/base-instruct"},
			{"id":"test/lightning-instruct"},
			{"id":"test/rerank-model"}
		]}`)
	}))
	defer server.Close()

	provider := newProvider("test", ProviderConfig{BaseURL: server.URL})
	model, err := provider.discoverModel(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if model.ID != "test/lightning-instruct" {
		t.Fatalf("model = %q", model.ID)
	}
}

func TestConfigValidation(t *testing.T) {
	config := Config{
		DefaultModel: "missing",
		Providers: map[string]ProviderConfig{
			"test": {BaseURL: "http://localhost"},
		},
		Models: map[string]ModelConfig{
			"other": {Provider: "test", Model: "m"},
		},
	}
	if err := config.validate(); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestSessionMessages(t *testing.T) {
	session := &Session{System: "be brief"}
	session.Add("user", "hi")
	session.Add("assistant", "hello")

	messages := session.requestMessages(Message{Role: "user", Content: "again"})
	if len(messages) != 4 {
		t.Fatalf("len = %d", len(messages))
	}
	if messages[0].Role != "system" || messages[0].Content != "be brief" {
		t.Fatalf("system message = %+v", messages[0])
	}
	if messages[3].Content != "again" {
		t.Fatalf("last message = %+v", messages[3])
	}
}

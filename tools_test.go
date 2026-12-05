package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolExecutorReadFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Tools: ToolsConfig{Workspace: dir}}
	ex := newToolExecutor(cfg)
	out := ex.Execute(context.Background(), "read_file", `{"path":"hello.txt"}`)
	if !strings.Contains(out, "1: line1") || !strings.Contains(out, "3: line3") {
		t.Fatalf("out=%q", out)
	}
}

func TestToolExecutorBlocksEscape(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{Tools: ToolsConfig{Workspace: dir}}
	ex := newToolExecutor(cfg)
	out := ex.Execute(context.Background(), "read_file", `{"path":"../etc/passwd"}`)
	if !strings.Contains(out, "Error:") {
		t.Fatalf("expected error, got %q", out)
	}
}

func TestToolExecutorBlocksSensitive(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Tools: ToolsConfig{Workspace: dir}}
	ex := newToolExecutor(cfg)
	out := ex.Execute(context.Background(), "read_file", `{"path":".env"}`)
	if !strings.Contains(out, "Error:") {
		t.Fatalf("expected error, got %q", out)
	}
}

func TestToolExecutorSearchFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Tools: ToolsConfig{Workspace: dir}}
	ex := newToolExecutor(cfg)
	out := ex.Execute(context.Background(), "search_files", `{"query":"Hello","glob":"*.go"}`)
	if !strings.Contains(out, "a.go:2:") {
		t.Fatalf("out=%q", out)
	}
}

func TestToolExecutorListFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Tools: ToolsConfig{Workspace: dir}}
	ex := newToolExecutor(cfg)
	out := ex.Execute(context.Background(), "list_files", `{"path":"."}`)
	if !strings.Contains(out, "a.go") || !strings.Contains(out, "sub/b.go") {
		t.Fatalf("out=%q", out)
	}
}

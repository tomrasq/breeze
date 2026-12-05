package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv(t *testing.T) {
	const existing = "BREEZE_TEST_DOTENV_EXISTING"
	t.Setenv(existing, "from-env")

	keys := []string{
		"BREEZE_TEST_DOTENV_PLAIN",
		"BREEZE_TEST_DOTENV_DOUBLE",
		"BREEZE_TEST_DOTENV_SINGLE",
		"BREEZE_TEST_DOTENV_COMMENT",
		"BREEZE_TEST_DOTENV_EXPORTED",
	}
	for _, key := range keys {
		key := key
		os.Unsetenv(key)
		t.Cleanup(func() { os.Unsetenv(key) })
	}

	path := filepath.Join(t.TempDir(), ".env")
	content := `# comment
BREEZE_TEST_DOTENV_PLAIN=value
BREEZE_TEST_DOTENV_DOUBLE="hello world"
BREEZE_TEST_DOTENV_SINGLE='literal # value'
BREEZE_TEST_DOTENV_COMMENT=abc # trailing comment
export BREEZE_TEST_DOTENV_EXPORTED=exported
BREEZE_TEST_DOTENV_EXISTING=from-file
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := loadDotEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != 5 {
		t.Fatalf("loaded = %d, want 5", loaded)
	}

	tests := map[string]string{
		"BREEZE_TEST_DOTENV_PLAIN":    "value",
		"BREEZE_TEST_DOTENV_DOUBLE":   "hello world",
		"BREEZE_TEST_DOTENV_SINGLE":   "literal # value",
		"BREEZE_TEST_DOTENV_COMMENT":  "abc",
		"BREEZE_TEST_DOTENV_EXPORTED": "exported",
		existing:                      "from-env",
	}
	for key, want := range tests {
		if got := os.Getenv(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestParseEnvValueEscapes(t *testing.T) {
	if got := parseEnvValue(`"hello\nworld"`); got != "hello\nworld" {
		t.Fatalf("escaped value = %q", got)
	}
	if got := parseEnvValue(`'a\b'`); got != `a\b` {
		t.Fatalf("single quoted value = %q", got)
	}
}

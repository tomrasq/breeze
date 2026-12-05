package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// loadDotEnv loads a simple KEY=VALUE file without overriding variables that
// are already present in the process environment.
func loadDotEnv(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)

	loaded := 0
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimSuffix(scanner.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if !validEnvKey(key) {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, parseEnvValue(strings.TrimSpace(value))); err != nil {
			return loaded, err
		}
		loaded++
	}
	if err := scanner.Err(); err != nil {
		return loaded, err
	}
	return loaded, nil
}

func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
			continue
		}
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func parseEnvValue(value string) string {
	if value == "" {
		return ""
	}

	if value[0] == '"' {
		var result strings.Builder
		escaped := false
		for i := 1; i < len(value); i++ {
			ch := value[i]
			if escaped {
				switch ch {
				case 'n':
					result.WriteByte('\n')
				case 'r':
					result.WriteByte('\r')
				case 't':
					result.WriteByte('\t')
				default:
					result.WriteByte(ch)
				}
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				return result.String()
			}
			result.WriteByte(ch)
		}
		return result.String()
	}

	if value[0] == '\'' {
		if end := strings.IndexByte(value[1:], '\''); end >= 0 {
			return value[1 : end+1]
		}
		return value[1:]
	}

	// Unquoted values may have an inline comment introduced by whitespace.
	for _, marker := range []string{" #", "\t#"} {
		if index := strings.Index(value, marker); index >= 0 {
			value = strings.TrimSpace(value[:index])
			break
		}
	}
	return value
}

func loadInitialEnv() {
	path := os.Getenv("BREEZE_ENV_FILE")
	if path == "" {
		path = ".env"
	}
	if _, err := loadDotEnv(path); err != nil {
		fmt.Fprintf(os.Stderr, "warning: load %s: %v\n", path, err)
	}
}

// loadGlobalEnv loads ~/.config/breeze/.env as a low-priority fallback.
// It never overrides variables already set in the process or loaded from CWD.
func loadGlobalEnv() {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	path := filepath.Join(dir, "breeze", ".env")
	if samePath(path, ".env") {
		return
	}
	if _, err := loadDotEnv(path); err != nil {
		fmt.Fprintf(os.Stderr, "warning: load %s: %v\n", path, err)
	}
}

func loadConfigDirEnv(configPath string) {
	if os.Getenv("BREEZE_ENV_FILE") != "" || configPath == "" {
		return
	}
	path := filepath.Join(filepath.Dir(configPath), ".env")
	if samePath(path, ".env") {
		return
	}
	if _, err := loadDotEnv(path); err != nil {
		fmt.Fprintf(os.Stderr, "warning: load %s: %v\n", path, err)
	}
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && absA == absB
}

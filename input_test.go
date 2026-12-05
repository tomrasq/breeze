package main

import (
	"io"
	"strings"
	"testing"
)

func TestShiftEnterReader(t *testing.T) {
	// Soft newline is represented as "\" + CR: readline submits the line and the
	// REPL continuation loop keeps reading on the next line.
	soft := "\\\r"
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"bare LF", "abc\ndef", "abc" + soft + "def"},
		{"CSI u", "abc\x1b[13;2udef", "abc" + soft + "def"},
		{"modifyOtherKeys", "abc\x1b[27;2;13~def", "abc" + soft + "def"},
		{"ESC LF", "abc\x1b\ndef", "abc" + soft + "def"},
		{"ESC CR", "abc\x1b\rdef", "abc" + soft + "def"},
		{"ESC CRLF", "abc\x1b\r\ndef", "abc" + soft + "def"},
		{"CR only", "abc\rdef", "abc\rdef"},
		{"CRLF", "abc\r\ndef", "abc\rdef"},
		{"arrow key unchanged", "\x1b[D", "\x1b[D"},
		{"double ESC clears prompt", "abc\x1b\x1bdef", "abc\x01\x0b\rdef"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newShiftEnterReader(strings.NewReader(tt.input))
			got, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestShiftEnterReaderClearFlag(t *testing.T) {
	reader := newShiftEnterReader(strings.NewReader("abc\x1b\x1b"))
	if _, err := io.ReadAll(reader); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !reader.takeClearAll() {
		t.Fatal("clear flag not set")
	}
	if reader.takeClearAll() {
		t.Fatal("clear flag should be consumed")
	}
}

package main

import (
	"reflect"
	"testing"
)

func TestCommandCompleter(t *testing.T) {
	models := []string{"glm", "kimi", "lightning", "minimax", "nemotron"}
	completer := &CommandCompleter{models: func() []string { return models }}

	tests := []struct {
		name       string
		line       string
		want       []string
		wantOffset int
	}{
		{name: "command prefix", line: "/mo", want: []string{"del", "dels"}, wantOffset: 3},
		{name: "exact command", line: "/model", want: []string{" "}, wantOffset: 6},
		{name: "model prefix", line: "/model l", want: []string{"ightning "}, wantOffset: 1},
		{name: "all models", line: "/model ", want: models, wantOffset: 0},
		{name: "system prefix", line: "/system r", want: []string{"eset "}, wantOffset: 1},
		{name: "non command", line: "hello", want: nil, wantOffset: 0},
		{name: "no subcommand", line: "/remote n", want: nil, wantOffset: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			line := []rune(test.line)
			got, offset := completer.Do(line, len(line))
			if offset != test.wantOffset {
				t.Fatalf("offset = %d, want %d", offset, test.wantOffset)
			}

			var gotStrings []string
			for _, completion := range got {
				gotStrings = append(gotStrings, string(completion))
			}
			if !reflect.DeepEqual(gotStrings, test.want) {
				t.Fatalf("completions = %#v, want %#v", gotStrings, test.want)
			}
		})
	}
}

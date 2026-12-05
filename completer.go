package main

import (
	"strings"

	"github.com/chzyer/readline"
)

var commandNames = []string{
	"/clear",
	"/compact",
	"/exit",
	"/help",
	"/info",
	"/model",
	"/models",
	"/quit",
	"/remote",
	"/system",
	"/?",
}

// CommandCompleter completes slash commands, model aliases, and the small set of
// /system subcommands. It intentionally does nothing for normal chat prompts.
type CommandCompleter struct {
	models func() []string
}

func (c *CommandCompleter) Do(line []rune, pos int) ([][]rune, int) {
	if pos > len(line) {
		pos = len(line)
	}
	before := string(line[:pos])
	if !strings.HasPrefix(before, "/") {
		return nil, 0
	}

	wordStart := strings.LastIndexAny(before, " \t") + 1
	word := before[wordStart:]

	// The cursor is still in the command name.
	if wordStart == 0 {
		return completeCandidates(commandNames, word)
	}

	fields := strings.Fields(before)
	if len(fields) == 0 {
		return nil, 0
	}

	var candidates []string
	switch strings.ToLower(fields[0]) {
	case "/model":
		candidates = c.models()
	case "/system":
		candidates = []string{"reset", "clear"}
	default:
		return nil, 0
	}
	return completeCandidates(candidates, word)
}

func completeCandidates(candidates []string, prefix string) ([][]rune, int) {
	prefixRunes := []rune(prefix)

	var matches []string
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, prefix) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		return nil, 0
	}

	// An exact match means completion is done; add the separator so the user can
	// keep typing the next argument.
	for _, candidate := range matches {
		if candidate == prefix {
			return [][]rune{[]rune(" ")}, len(prefixRunes)
		}
	}

	completions := make([][]rune, 0, len(matches))
	for _, candidate := range matches {
		candidateRunes := []rune(candidate)
		completions = append(completions, candidateRunes[len(prefixRunes):])
	}
	if len(completions) == 1 {
		completions[0] = append(completions[0], ' ')
	}
	return completions, len(prefixRunes)
}

func newCompleter(cfg *Config) readline.AutoCompleter {
	return &CommandCompleter{models: cfg.ModelNames}
}

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var (
	boldPattern    = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
	italicPattern  = regexp.MustCompile(`\*([^*]+)\*|_([^_]+)_`)
	linkPattern    = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	headingPattern = regexp.MustCompile(`^ {0,3}#{1,6} +(.+)$`)
)

type markdownWriter struct {
	out      io.Writer
	pending  []byte
	inFence  bool
	useStyle bool
}

func newMarkdownWriter(out io.Writer) *markdownWriter {
	useStyle := false
	if f, ok := out.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			useStyle = true
		}
	}
	return &markdownWriter{out: out, useStyle: useStyle}
}

func (w *markdownWriter) Write(data []byte) (int, error) {
	total := len(data)
	for len(data) > 0 {
		index := bytes.IndexByte(data, '\n')
		if index < 0 {
			w.pending = append(w.pending, data...)
			break
		}
		w.pending = append(w.pending, data[:index]...)
		w.writeLine(string(w.pending))
		w.pending = w.pending[:0]
		data = data[index+1:]
	}
	return total, nil
}

func (w *markdownWriter) Close() {
	if len(w.pending) > 0 {
		w.writeLine(string(w.pending))
		w.pending = w.pending[:0]
	}
}

func (w *markdownWriter) writeLine(line string) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") {
		if !w.inFence {
			fmt.Fprintln(w.out)
		}
		w.inFence = !w.inFence
		fmt.Fprintln(w.out, line)
		if !w.inFence {
			fmt.Fprintln(w.out)
		}
		return
	}
	if w.inFence {
		fmt.Fprintln(w.out, line)
		return
	}

	if match := headingPattern.FindStringSubmatch(line); match != nil {
		if w.useStyle {
			fmt.Fprintf(w.out, "\033[1m%s\033[0m\n", renderInline(match[1], true))
		} else {
			fmt.Fprintf(w.out, "%s\n", renderInline(match[1], false))
		}
		return
	}

	if trimmed == "---" || trimmed == "***" || trimmed == "___" {
		fmt.Fprintln(w.out, strings.Repeat("-", 40))
		return
	}

	fmt.Fprintln(w.out, renderInline(line, w.useStyle))
}

func renderInline(text string, styles bool) string {
	var result strings.Builder
	for index, segment := range strings.Split(text, "`") {
		if index%2 == 1 {
			if styles {
				result.WriteString("\033[36m")
				result.WriteString(segment)
				result.WriteString("\033[0m")
			} else {
				result.WriteString(segment)
			}
			continue
		}
		result.WriteString(renderEmphasis(segment, styles))
	}
	return result.String()
}

func renderEmphasis(text string, styles bool) string {
	replaced := linkPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := linkPattern.FindStringSubmatch(match)
		if len(parts) == 3 {
			return parts[1] + " (" + parts[2] + ")"
		}
		return match
	})

	if styles {
		replaced = boldPattern.ReplaceAllStringFunc(replaced, func(match string) string {
			parts := boldPattern.FindStringSubmatch(match)
			text := parts[1]
			if text == "" {
				text = parts[2]
			}
			return "\033[1m" + text + "\033[0m"
		})
		replaced = italicPattern.ReplaceAllStringFunc(replaced, func(match string) string {
			parts := italicPattern.FindStringSubmatch(match)
			text := parts[1]
			if text == "" {
				text = parts[2]
			}
			return "\033[3m" + text + "\033[0m"
		})
	} else {
		replaced = boldPattern.ReplaceAllString(replaced, "$1$2")
		replaced = italicPattern.ReplaceAllString(replaced, "$1$2")
	}
	return replaced
}

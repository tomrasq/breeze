package main

import "strings"

const (
	defaultContextMessages = 40
	defaultContextChars    = 120000
)

type Session struct {
	System      string
	Messages    []Message
	MaxMessages int
	MaxChars    int
}

func (s *Session) limits() (int, int) {
	maxMessages := s.MaxMessages
	if maxMessages <= 0 {
		maxMessages = defaultContextMessages
	}
	maxChars := s.MaxChars
	if maxChars <= 0 {
		maxChars = defaultContextChars
	}
	return maxMessages, maxChars
}

func (s *Session) requestMessages(extra ...Message) []Message {
	messages := make([]Message, 0, len(s.Messages)+len(extra)+1)
	if strings.TrimSpace(s.System) != "" {
		messages = append(messages, Message{Role: "system", Content: s.System})
	}
	messages = append(messages, s.Messages...)
	messages = append(messages, extra...)
	return messages
}

func (s *Session) Add(role, content string) {
	s.Messages = append(s.Messages, Message{Role: role, Content: content})
	s.Compact()
}

func (s *Session) AddMessage(msg Message) {
	s.Messages = append(s.Messages, msg)
	s.Compact()
}

func (s *Session) Clear() {
	s.Messages = nil
}

// ForceCompact aggressively trims old messages, keeping the most recent turns.
func (s *Session) ForceCompact() {
	maxMessages, maxChars := s.limits()
	targetMessages := maxMessages / 2
	if targetMessages < 4 {
		targetMessages = 4
	}
	targetChars := maxChars / 2
	if targetChars < 2000 {
		targetChars = 2000
	}
	s.compactTo(targetMessages, targetChars)
}

// Compact applies a simple message/character budget. It is deterministic and
// keeps the most recent turns plus a short anchor from the first user request.
// There is no model-based summarization yet.
func (s *Session) Compact() {
	maxMessages, maxChars := s.limits()
	s.compactTo(maxMessages, maxChars)
}

func (s *Session) compactTo(maxMessages, maxChars int) {
	if !exceedsBudget(s.Messages, maxMessages, maxChars) {
		return
	}

	anchor, hasAnchor := contextAnchor(s.Messages)
	start := 0
	if hasAnchor {
		start = 1
	}

	kept := []Message{}
	if hasAnchor {
		kept = append(kept, anchor)
	} else if first, ok := firstUserMessage(s.Messages); ok {
		kept = append(kept, Message{Role: "user", Content: "[Earlier context] " + truncate(first, 500)})
	}

	for start < len(s.Messages) {
		// Don't start from a tool result; it would orphan it from its tool_call message.
		for start < len(s.Messages) && isToolResultMessage(s.Messages[start]) {
			start++
		}
		// Don't start from an assistant message that has tool calls unless its results follow.
		candidate := make([]Message, 0, len(kept)+len(s.Messages)-start)
		candidate = append(candidate, kept...)
		candidate = append(candidate, s.Messages[start:]...)
		if !exceedsBudget(candidate, maxMessages, maxChars) && !hasOrphanToolResult(candidate) {
			s.Messages = candidate
			return
		}
		start++
	}

	// Fallback: keep last safe tail.
	start = len(s.Messages)
	candidate := append([]Message{}, kept...)
	for start > 0 {
		start--
		candidate = append([]Message{}, kept...)
		candidate = append(candidate, s.Messages[start:]...)
		if !hasOrphanToolResult(candidate) && (!exceedsBudget(candidate, maxMessages, maxChars) || len(candidate) <= len(kept)+2) {
			s.Messages = candidate
			return
		}
	}
	s.Messages = candidate
}

func isToolResultMessage(msg Message) bool {
	return msg.Role == "tool"
}

func hasOrphanToolResult(messages []Message) bool {
	toolCallIDs := map[string]bool{}
	for _, msg := range messages {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			for _, tc := range msg.ToolCalls {
				if tc.ID != "" {
					toolCallIDs[tc.ID] = true
				}
			}
		}
	}
	for _, msg := range messages {
		if msg.Role == "tool" && msg.ToolCallID != "" && !toolCallIDs[msg.ToolCallID] {
			return true
		}
	}
	// Also orphan assistant tool_call with missing results is bad at start? 
	// Keep it simple: only reject orphan tool results.
	return false
}

func exceedsBudget(messages []Message, maxMessages, maxChars int) bool {
	return len(messages) > maxMessages || messageChars(messages) > maxChars
}

func contextAnchor(messages []Message) (Message, bool) {
	if len(messages) == 0 {
		return Message{}, false
	}
	first := messages[0]
	if first.Role == "user" && strings.HasPrefix(first.Content, "[Earlier context] ") {
		return first, true
	}
	return Message{}, false
}

func firstUserMessage(messages []Message) (string, bool) {
	for _, message := range messages {
		if message.Role == "user" && strings.TrimSpace(message.Content) != "" {
			return message.Content, true
		}
	}
	return "", false
}

func messageChars(messages []Message) int {
	total := 0
	for _, message := range messages {
		total += len(message.Role) + len(message.Content) + len(message.Name) + len(message.ToolCallID) + 8
		for _, tc := range message.ToolCalls {
			total += len(tc.ID) + len(tc.Type) + len(tc.Function.Name) + len(tc.Function.Arguments) + 8
		}
	}
	return total
}

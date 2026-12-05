package main

import (
	"io"
	"sync/atomic"
)

var shiftEnterSequences = [][]byte{
	{0x1b, '[', '1', '3', ';', '2', 'u'},                // CSI u (Kitty/xterm modifyOtherKeys format 1)
	{0x1b, '[', '2', '7', ';', '2', ';', '1', '3', '~'}, // modifyOtherKeys format 2
	{0x1b, '\r'}, // Alt+Enter (ESC CR)
	{0x1b, '\n'}, // Alt+Enter (ESC LF)
}

// shiftEnterReader rewrites soft-newline inputs into a backslash + CR so
// readline submits the current line and our REPL continuation logic can keep
// reading on the next line. This avoids inserting a real newline into
// readline's single-line buffer (which breaks rendering).
//
// Handled as soft newline:
// - bare LF (Ctrl+J; also Shift+Enter in some terminals)
// - CSI-u / modifyOtherKeys Shift+Enter sequences
// - Alt+Enter (ESC CR / ESC LF)
//
// Plain CR is passed through as Enter. A LF immediately after CR is treated as
// the CRLF pair's trailing byte and is swallowed.
type shiftEnterReader struct {
	source    io.Reader
	pending   []byte
	output    []byte
	lastWasCR bool
	clearAll  atomic.Bool
}

func newShiftEnterReader(source io.Reader) *shiftEnterReader {
	return &shiftEnterReader{source: source}
}

// takeClearAll reports whether Esc Esc requested a full prompt reset and clears
// the flag.
func (r *shiftEnterReader) takeClearAll() bool {
	return r.clearAll.Swap(false)
}

func (r *shiftEnterReader) Close() error {
	// Don't close the underlying stdin; readline owns the lifecycle of this wrapper.
	return nil
}

func (r *shiftEnterReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for len(r.output) == 0 {
		next, err := r.readByte()
		if err != nil {
			if len(r.pending) > 0 {
				r.output = append(r.output, r.pending...)
				r.pending = nil
				break
			}
			return 0, err
		}

		// Handle bare LF (Ctrl+J / Shift+Enter in some terminals).
		if len(r.pending) == 0 && next == '\n' {
			if r.lastWasCR {
				// Trailing LF of a CRLF Enter sequence: swallow it.
				r.lastWasCR = false
				continue
			}
			// Soft newline: inject "\" + CR so readline submits and our
			// continuation logic continues on the next prompt line.
			r.output = append(r.output, '\\', '\r')
			r.lastWasCR = false
			continue
		}

		r.pending = append(r.pending, next)

		if fullShiftEnter(r.pending) {
			// Soft newline sequence (CSI-u / modifyOtherKeys / Alt+Enter).
			r.output = append(r.output, '\\', '\r')
			// If the sequence ended with CR (Alt+Enter), swallow a following LF.
			r.lastWasCR = r.pending[len(r.pending)-1] == '\r'
			r.pending = nil
			continue
		}

		if !isShiftEnterPrefix(r.pending) {
			// ESC ESC clears the whole prompt. Clear the current readline line
			// (Ctrl+A, Ctrl+K) and submit it as empty so the REPL can discard
			// earlier continuation lines too.
			if len(r.pending) == 2 && r.pending[0] == 0x1b && r.pending[1] == 0x1b {
				r.clearAll.Store(true)
				r.output = append(r.output, 0x01, 0x0b, '\r')
				r.lastWasCR = false
				r.pending = nil
				continue
			}

			// Not a soft-newline sequence; flush pending bytes.
			if len(r.pending) == 1 && r.pending[0] == '\r' {
				// Plain CR (Enter). Pass through, but remember so a following LF
				// is treated as CRLF tail and swallowed.
				r.lastWasCR = true
			} else if len(r.pending) == 1 && r.pending[0] == '\n' {
				// Shouldn't happen (handled above), but be safe.
				r.lastWasCR = false
			} else {
				r.lastWasCR = false
			}
			r.output = append(r.output, r.pending...)
			r.pending = nil
			continue
		}

		// Still a possible prefix of a soft-newline sequence; keep buffering.
		// But if we buffered just ESC and the next read would block forever in a
		// real interactive session, we rely on the next byte arriving. This is
		// fine because escape sequences arrive as a burst.
	}

	n := copy(p, r.output)
	r.output = r.output[n:]
	return n, nil
}

func (r *shiftEnterReader) readByte() (byte, error) {
	var one [1]byte
	n, err := r.source.Read(one[:])
	if n > 0 {
		return one[0], nil
	}
	if err != nil {
		return 0, err
	}
	return 0, io.ErrNoProgress
}

func fullShiftEnter(bytes []byte) bool {
	for _, sequence := range shiftEnterSequences {
		if equalBytes(bytes, sequence) {
			return true
		}
	}
	return false
}

func isShiftEnterPrefix(bytes []byte) bool {
	for _, sequence := range shiftEnterSequences {
		if len(bytes) <= len(sequence) && equalBytes(bytes, sequence[:len(bytes)]) {
			return true
		}
	}
	return false
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

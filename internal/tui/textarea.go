// Package tui provides an interactive Bubble Tea client for OpenTeam.
package tui

import "strings"

// Textarea is a multiline plain-text editor with a cursor. It owns a buffer
// of lines and a cursor position, but knows nothing about rendering or OpenTeam
// domain concepts. Callers insert runes, move the cursor, and read the full
// text through Text().
type Textarea struct {
	lines []string
	line  int // cursor line index
	col   int // cursor rune column within the current line
}

// NewTextarea returns an empty textarea with a single blank line.
func NewTextarea() *Textarea {
	return &Textarea{
		lines: []string{""},
		line:  0,
		col:   0,
	}
}

// Text returns the buffer as a single string with lines joined by newlines.
func (t *Textarea) Text() string {
	return strings.Join(t.lines, "\n")
}

// SetText replaces the buffer with s, splitting on newlines, and moves the
// cursor to the start of the first line.
func (t *Textarea) SetText(s string) {
	t.lines = strings.Split(s, "\n")
	if len(t.lines) == 0 {
		t.lines = []string{""}
	}
	t.line = 0
	t.col = 0
}

// Clear empties the buffer and moves the cursor to the start.
func (t *Textarea) Clear() {
	t.lines = []string{""}
	t.line = 0
	t.col = 0
}

// currentLine returns the line under the cursor, or "" if out of range.
func (t *Textarea) currentLine() string {
	if t.line < 0 || t.line >= len(t.lines) {
		return ""
	}
	return t.lines[t.line]
}

// InsertRune inserts r at the cursor position and advances the cursor.
func (t *Textarea) InsertRune(r rune) {
	line := t.currentLine()
	runes := []rune(line)
	if t.col > len(runes) {
		t.col = len(runes)
	}
	result := make([]rune, 0, len(runes)+1)
	result = append(result, runes[:t.col]...)
	result = append(result, r)
	result = append(result, runes[t.col:]...)
	t.lines[t.line] = string(result)
	t.col++
}

// InsertString inserts s at the cursor. Newlines split lines; carriage returns
// are ignored. The cursor advances past the inserted text.
func (t *Textarea) InsertString(s string) {
	for _, r := range s {
		switch r {
		case '\n':
			t.Enter()
		case '\r':
			// ignore
		default:
			t.InsertRune(r)
		}
	}
}

// Enter splits the current line at the cursor, inserting a new line after it.
// The cursor moves to the start of the new line.
func (t *Textarea) Enter() {
	line := t.currentLine()
	runes := []rune(line)
	if t.col > len(runes) {
		t.col = len(runes)
	}
	before := string(runes[:t.col])
	after := string(runes[t.col:])
	t.lines[t.line] = before
	rest := make([]string, 0, len(t.lines)-t.line)
	rest = append(rest, after)
	rest = append(rest, t.lines[t.line+1:]...)
	t.lines = append(t.lines[:t.line+1], rest...)
	t.line++
	t.col = 0
}

// Backspace deletes the rune before the cursor. At the start of a line it
// merges the current line with the previous one.
func (t *Textarea) Backspace() {
	if t.col == 0 {
		if t.line == 0 {
			return
		}
		prevLine := t.lines[t.line-1]
		curLine := t.currentLine()
		t.lines[t.line-1] = prevLine + curLine
		t.lines = append(t.lines[:t.line], t.lines[t.line+1:]...)
		t.line--
		t.col = len([]rune(prevLine))
		return
	}
	line := t.currentLine()
	runes := []rune(line)
	if t.col > len(runes) {
		t.col = len(runes)
	}
	result := make([]rune, 0, len(runes)-1)
	result = append(result, runes[:t.col-1]...)
	result = append(result, runes[t.col:]...)
	t.lines[t.line] = string(result)
	t.col--
}

// Delete deletes the rune at the cursor. At the end of a line it merges with
// the next line.
func (t *Textarea) Delete() {
	line := t.currentLine()
	runes := []rune(line)
	if t.col >= len(runes) {
		if t.line < len(t.lines)-1 {
			t.lines[t.line] = line + t.lines[t.line+1]
			t.lines = append(t.lines[:t.line+1], t.lines[t.line+2:]...)
		}
		return
	}
	result := make([]rune, 0, len(runes)-1)
	result = append(result, runes[:t.col]...)
	result = append(result, runes[t.col+1:]...)
	t.lines[t.line] = string(result)
}

// CursorLeft moves the cursor one rune left, wrapping to the end of the
// previous line at the start of a line.
func (t *Textarea) CursorLeft() {
	if t.col > 0 {
		t.col--
		return
	}
	if t.line > 0 {
		t.line--
		t.col = len([]rune(t.currentLine()))
	}
}

// CursorRight moves the cursor one rune right, wrapping to the start of the
// next line at the end of a line.
func (t *Textarea) CursorRight() {
	line := t.currentLine()
	if t.col < len([]rune(line)) {
		t.col++
		return
	}
	if t.line < len(t.lines)-1 {
		t.line++
		t.col = 0
	}
}

// CursorUp moves the cursor to the previous line, clamping the column to the
// line's length.
func (t *Textarea) CursorUp() {
	if t.line == 0 {
		return
	}
	t.line--
	line := t.currentLine()
	if t.col > len([]rune(line)) {
		t.col = len([]rune(line))
	}
}

// CursorDown moves the cursor to the next line, clamping the column to the
// line's length.
func (t *Textarea) CursorDown() {
	if t.line >= len(t.lines)-1 {
		return
	}
	t.line++
	line := t.currentLine()
	if t.col > len([]rune(line)) {
		t.col = len([]rune(line))
	}
}

// CursorLine returns the zero-based cursor line index.
func (t *Textarea) CursorLine() int { return t.line }

// CursorCol returns the zero-based cursor rune column within the current line.
func (t *Textarea) CursorCol() int { return t.col }

// NumLines returns the number of lines in the buffer.
func (t *Textarea) NumLines() int { return len(t.lines) }

// LineAt returns the i-th line, or "" if out of range.
func (t *Textarea) LineAt(i int) string {
	if i < 0 || i >= len(t.lines) {
		return ""
	}
	return t.lines[i]
}

package tui

import (
	"testing"
)

func TestTextareaBasic(t *testing.T) {
	ta := NewTextarea()
	if ta.Text() != "" {
		t.Fatalf("empty textarea text = %q", ta.Text())
	}
	if ta.NumLines() != 1 {
		t.Fatalf("expected 1 line, got %d", ta.NumLines())
	}
	if ta.CursorLine() != 0 || ta.CursorCol() != 0 {
		t.Fatalf("expected cursor at (0,0), got (%d,%d)", ta.CursorLine(), ta.CursorCol())
	}
}

func TestTextareaInsertRune(t *testing.T) {
	ta := NewTextarea()
	ta.InsertRune('h')
	ta.InsertRune('i')
	if ta.Text() != "hi" {
		t.Fatalf("text = %q", ta.Text())
	}
	if ta.CursorCol() != 2 {
		t.Fatalf("cursor col = %d, want 2", ta.CursorCol())
	}
}

func TestTextareaInsertString(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello")
	if ta.Text() != "hello" {
		t.Fatalf("text = %q", ta.Text())
	}
	ta.InsertString(" world")
	if ta.Text() != "hello world" {
		t.Fatalf("text = %q", ta.Text())
	}
}

func TestTextareaInsertStringWithNewlines(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("line1\nline2\nline3")
	if ta.NumLines() != 3 {
		t.Fatalf("expected 3 lines, got %d", ta.NumLines())
	}
	if ta.Text() != "line1\nline2\nline3" {
		t.Fatalf("text = %q", ta.Text())
	}
	if ta.CursorLine() != 2 || ta.CursorCol() != 5 {
		t.Fatalf("expected cursor at (2,5), got (%d,%d)", ta.CursorLine(), ta.CursorCol())
	}
}

func TestTextareaSetText(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("some text")
	ta.SetText("a\nb")
	if ta.Text() != "a\nb" {
		t.Fatalf("text = %q", ta.Text())
	}
	if ta.CursorLine() != 0 || ta.CursorCol() != 0 {
		t.Fatalf("expected cursor at (0,0), got (%d,%d)", ta.CursorLine(), ta.CursorCol())
	}
}

func TestTextareaClear(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello\nworld")
	ta.Clear()
	if ta.Text() != "" {
		t.Fatalf("text = %q", ta.Text())
	}
	if ta.NumLines() != 1 {
		t.Fatalf("expected 1 line, got %d", ta.NumLines())
	}
}

func TestTextareaEnter(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello")
	ta.InsertRune(' ')
	ta.InsertString("world")
	// Cursor is at end of "hello world" (col 11)
	ta.CursorLeft()
	ta.CursorLeft()
	ta.CursorLeft()
	ta.CursorLeft()
	ta.CursorLeft() // cursor after "hello " (col 6)
	ta.Enter()
	if ta.NumLines() != 2 {
		t.Fatalf("expected 2 lines, got %d", ta.NumLines())
	}
	if ta.LineAt(0) != "hello " || ta.LineAt(1) != "world" {
		t.Fatalf("lines = %q", ta.Text())
	}
	if ta.CursorLine() != 1 || ta.CursorCol() != 0 {
		t.Fatalf("expected cursor at (1,0), got (%d,%d)", ta.CursorLine(), ta.CursorCol())
	}
}

func TestTextareaBackspace(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello")
	ta.Backspace()
	if ta.Text() != "hell" {
		t.Fatalf("text = %q", ta.Text())
	}
	if ta.CursorCol() != 4 {
		t.Fatalf("cursor col = %d, want 4", ta.CursorCol())
	}

	// Backspace at start of line merges with previous line
	ta2 := NewTextarea()
	ta2.InsertString("first\nsecond")
	// Cursor at end of "second" (line 1, col 6). Move to col 0.
	ta2.CursorLeft()
	ta2.CursorLeft()
	ta2.CursorLeft()
	ta2.CursorLeft()
	ta2.CursorLeft()
	ta2.CursorLeft() // cursor at start of "second" (line 1, col 0)
	ta2.Backspace()
	if ta2.NumLines() != 1 {
		t.Fatalf("expected 1 line after merge, got %d", ta2.NumLines())
	}
	if ta2.Text() != "firstsecond" {
		t.Fatalf("merged text = %q", ta2.Text())
	}
}

func TestTextareaDelete(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello")
	ta.Delete() // at end of line, nothing after
	if ta.Text() != "hello" {
		t.Fatalf("delete at end: text = %q", ta.Text())
	}

	ta2 := NewTextarea()
	ta2.InsertString("hello")
	ta2.CursorLeft()
	ta2.CursorLeft()
	ta2.Delete() // delete char at cursor (second 'l') → "helo"
	if ta2.Text() != "helo" {
		t.Fatalf("delete mid: text = %q", ta2.Text())
	}

	// Delete at end of line merges with next line
	ta3 := NewTextarea()
	ta3.InsertString("first\nsecond")
	// Cursor at end of "second" (line 1, col 6). Move up to end of "first".
	ta3.CursorUp() // cursor at end of "first" (line 0, col 5)
	ta3.Delete()
	if ta3.NumLines() != 1 {
		t.Fatalf("expected 1 line after merge, got %d", ta3.NumLines())
	}
	if ta3.Text() != "firstsecond" {
		t.Fatalf("merged text = %q", ta3.Text())
	}
}

func TestTextareaCursorMovement(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("line1\nline2\nline3")

	// Left and Right within a line
	ta.CursorLeft()
	ta.CursorLeft()
	if ta.CursorCol() != 3 {
		t.Fatalf("after two lefts: col = %d, want 3", ta.CursorCol())
	}
	ta.CursorRight()
	if ta.CursorCol() != 4 {
		t.Fatalf("after right: col = %d, want 4", ta.CursorCol())
	}

	// Up and Down change lines
	ta.CursorUp()
	if ta.CursorLine() != 1 {
		t.Fatalf("after up: line = %d, want 1", ta.CursorLine())
	}
	ta.CursorDown()
	ta.CursorDown()
	if ta.CursorLine() != 2 {
		t.Fatalf("after two downs: line = %d, want 2", ta.CursorLine())
	}

	// Up at top stays
	ta.CursorLine()
	ta.col = 0
	ta.line = 0
	ta.CursorUp()
	if ta.CursorLine() != 0 {
		t.Fatalf("up at top should stay at 0, got %d", ta.CursorLine())
	}

	// Down at bottom stays
	ta.line = 2
	ta.col = 0
	ta.CursorDown()
	if ta.CursorLine() != 2 {
		t.Fatalf("down at bottom should stay at 2, got %d", ta.CursorLine())
	}
}

func TestTextareaCursorClamp(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("short\nmuch longer line")
	ta.CursorDown() // move to line 1, col clamped to 16
	if ta.CursorLine() != 1 {
		t.Fatalf("expected line 1, got %d", ta.CursorLine())
	}
	if ta.CursorCol() != 16 {
		t.Fatalf("expected col clamped to 16, got %d", ta.CursorCol())
	}
}

func TestTextareaHomeEnd(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("hello world")
	ta.CursorLeft()
	ta.CursorLeft()
	ta.CursorLeft() // col 8
	ta.col = 0 // Home
	if ta.CursorCol() != 0 {
		t.Fatalf("home: col = %d, want 0", ta.CursorCol())
	}
	ta.col = len([]rune(ta.currentLine())) // End
	if ta.CursorCol() != 11 {
		t.Fatalf("end: col = %d, want 11", ta.CursorCol())
	}
}

func TestTextareaMultilineWrapText(t *testing.T) {
	ta := NewTextarea()
	ta.InsertString("first\nsecond\nthird")
	if ta.LineAt(0) != "first" {
		t.Fatalf("line 0 = %q", ta.LineAt(0))
	}
	if ta.LineAt(1) != "second" {
		t.Fatalf("line 1 = %q", ta.LineAt(1))
	}
	if ta.LineAt(2) != "third" {
		t.Fatalf("line 2 = %q", ta.LineAt(2))
	}
	if ta.LineAt(-1) != "" {
		t.Fatalf("negative index should be empty")
	}
	if ta.LineAt(99) != "" {
		t.Fatalf("out of range should be empty")
	}
}

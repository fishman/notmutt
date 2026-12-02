// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v3"
)

// TestPasteDropAttaches: a file dropped into compose arrives as a pasted
// path (foot on the alternate screen: unquoted, spaces unescaped) and
// attaches; in the open attach prompt it attaches and closes the prompt.
func TestPasteDropAttaches(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "my report.pdf"), filepath.Join(dir, "c.png")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := openDialogue(t, model(), "t1")
	next, _ := m.Update(PasteMsg{Text: a + " " + b})
	m = next
	if got := m.tabs[0].Attachments; len(got) != 2 || got[0].Path != a || got[1].Path != b {
		t.Fatalf("attachments = %+v", got)
	}
	m = press(t, m, "a")
	next, _ = m.Update(PasteMsg{Text: "'" + a + "'"})
	m = next
	if m.dialogue != nil || len(m.tabs[0].Attachments) != 3 {
		t.Fatalf("a drop into the attach prompt must attach and close it: %+v, %d", m.dialogue, len(m.tabs[0].Attachments))
	}
}

// TestPasteTextInsertsInPrompt: a paste that is not a drop lands in the
// open text field as one line, never as key bindings.
func TestPasteTextInsertsInPrompt(t *testing.T) {
	m := openDialogue(t, model(), "t1")
	m = press(t, m, "a")
	next, _ := m.Update(PasteMsg{Text: "not a\nfile"})
	m = next
	if d := textD(m); d == nil || d.input != "not a file" {
		t.Fatalf("paste must insert the text: %+v", m.dialogue)
	}
	idx := model()
	next, cmd := idx.Update(PasteMsg{Text: "q"})
	if cmd != nil || next.mode != "index" {
		t.Fatal("a paste outside a text field must not run bindings")
	}
}

// TestPasteCollector: the loop turns a bracketed paste (start, keys, end)
// into one PasteMsg and leaves other keys alone.
func TestPasteCollector(t *testing.T) {
	var p pasteCollector
	if _, ok := p.feed(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone)); ok {
		t.Fatal("a key outside a paste is not consumed")
	}
	evs := []tcell.Event{
		tcell.NewEventPaste(true),
		tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone),
		tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone),
		tcell.NewEventKey(tcell.KeyRune, "é", tcell.ModNone),
		tcell.NewEventPaste(false),
	}
	var msg any
	for _, ev := range evs {
		got, ok := p.feed(ev)
		if !ok {
			t.Fatalf("paste event %T not consumed", ev)
		}
		msg = got
	}
	if pm, ok := msg.(PasteMsg); !ok || pm.Text != "q\né" {
		t.Fatalf("paste = %#v", msg)
	}
}

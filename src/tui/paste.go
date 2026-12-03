// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	"github.com/gdamore/tcell/v3"

	"notmutt/compose"
)

// maxPaste caps one bracketed paste; the rest is dropped.
const maxPaste = 1 << 20

// PasteMsg is one bracketed paste: the text a terminal delivered between
// its paste markers (a file drop arrives this way too).
type PasteMsg struct{ Text string }

// pasteCollector folds tcell's paste events (start, the pasted keys, end)
// into one PasteMsg, so pasted text never fires key bindings.
type pasteCollector struct {
	on bool
	b  strings.Builder
}

// feed consumes ev when it belongs to a paste; msg is the PasteMsg on the
// closing marker, nil otherwise.
func (p *pasteCollector) feed(ev tcell.Event) (msg any, consumed bool) {
	switch e := ev.(type) {
	case *tcell.EventPaste:
		if e.Start() {
			p.on = true
			p.b.Reset()
			return nil, true
		}
		p.on = false
		return PasteMsg{Text: p.b.String()}, true
	case *tcell.EventKey:
		if !p.on {
			return nil, false
		}
		if p.b.Len() < maxPaste && e.Pressed() {
			switch e.Key() {
			case tcell.KeyRune:
				p.b.WriteString(e.Str())
			case tcell.KeyEnter:
				p.b.WriteByte('\n')
			case tcell.KeyTab:
				p.b.WriteByte('\t')
			}
		}
		return nil, true
	}
	return nil, false
}

// paste routes a PasteMsg: in compose (no dialogue or the attach prompt) a
// file drop attaches through the attach path; else the text goes to the
// open text field as one line. Without a field the paste is ignored.
func (m Model) paste(text string) (Model, Cmd) {
	attach, _ := m.dialogue.(*textDialogue)
	if m.mode == "compose" && m.tabIdx > 0 && (m.dialogue == nil || attach != nil && attach.field == "attach") {
		if paths, ok := compose.DroppedPaths(text, compose.IsAttachable); ok {
			st := &m.tabs[m.tabIdx-1]
			m.dialogue = nil
			for _, p := range paths {
				// an over-limit folder asks; the paths after it are dropped
				if ask, err := attachPath(st, p); err != nil || ask != nil {
					m.dialogue = ask
					break
				}
			}
			return m, nil
		}
	}
	if m.dialogue == nil {
		return m, nil
	}
	line := strings.Join(strings.Fields(text), " ")
	d, cmd := m.dialogue.handle(&m, KeyPressMsg{Text: line, Code: tcell.KeyRune})
	m.dialogue = d
	return m, cmd
}

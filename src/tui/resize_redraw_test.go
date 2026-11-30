// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v3"

	"notmutt/config"
	"notmutt/core"
)

// TestLoopResizeRepaintsWholeScreen pins the resize contract: a resize
// event redraws every row once. The terminal's contents are unknown after
// a resize (the emulator reflowed or wiped them), so the push diff against
// the last frame must not skip rows - an identical frame would otherwise
// leave the wiped cells blank.
func TestLoopResizeRepaintsWholeScreen(t *testing.T) {
	const w, h = 80, 24
	view := core.NewView("inbox", "tag:inbox")
	view.MergeThreads([]*core.Thread{core.NewThread("t1", []*core.Message{
		{ID: "m1", Timestamp: 1, Author: "Ann", Subject: "hello", Tags: []string{"inbox"}},
	})})
	bus := core.NewBus()
	m := New(view, bus.Subscribe(), testBindings(), testTagActions(), bus, config.NewStore(config.Default()), config.Default().UI)
	s := newSim(t, w, h)
	quitCh := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- runLoop(m, s, quitCh) }()
	defer func() { close(quitCh); <-done }()

	waitScreen(t, s, w, h, func(cs []fakeCell) bool { return strings.Contains(rowText(cs, w, 1), "hello") })
	before := copyCells(cellsOf(s))

	syncs := s.syncCount()
	s.SetSize(w, h) // the emulator wipes its cells on a resize...
	s.EventQ() <- tcell.NewEventResize(w, h)
	waitScreen(t, s, w, h, func(cs []fakeCell) bool { return sameCells(before, cs) }) // ...and the app must repaint all of it
	// tcell's Sync draws immediately: it must come once, after the new
	// frame is written (clear + full repaint in one draw), never before it
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.syncs) != syncs+1 || !sameCells(before, s.syncs[syncs]) {
		t.Fatalf("want one Sync after the frame was written: %d syncs, frame at Sync equal=%v", len(s.syncs)-syncs, len(s.syncs) > syncs && sameCells(before, s.syncs[syncs]))
	}
}

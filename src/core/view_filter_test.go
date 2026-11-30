// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package core

import "testing"

// filterFixture is a three-message chain; filter "match" shows [b c]
// (full-space rows a=0 b=1 c=2).
func filterFixture(t *testing.T) *View {
	t.Helper()
	mk := func(id string, ts int64, subj string, refs ...string) *Message {
		m := msg(id, ts, refs...)
		m.Subject = subj
		return m
	}
	v := NewView("inbox", "tag:inbox")
	v.MergeThreads([]*Thread{NewThread("t1", []*Message{mk("a", 1, "xx"), mk("b", 2, "yy match", "a"), mk("c", 3, "zz match", "b")})})
	v.SetFilter("match")
	if n := len(v.Rows()); n != 2 {
		t.Fatalf("fixture: want 2 filtered rows, got %d", n)
	}
	return v
}

// TestCursorIndexUnderFilter pins the cursor index convention: lastRow is
// full-space, every reader/writer converts through the filter maps, so
// CursorRow and RevealMsg never leak a filtered index into it.
func TestCursorIndexUnderFilter(t *testing.T) {
	t.Run("CursorRow by id", func(t *testing.T) {
		v := filterFixture(t)
		v.SetCursor("c")
		v.SetCursorIndex(1)
		if r, _ := v.CursorRow(); r.Msg.ID != "c" {
			t.Fatalf("CursorRow = %s, want c", r.Msg.ID)
		}
		if got := v.CursorRowIndex(); got != 1 {
			t.Fatalf("CursorRowIndex after CursorRow = %d, want 1", got)
		}
	})
	t.Run("CursorRow by index fallback", func(t *testing.T) {
		v := filterFixture(t)
		v.SetCursorIndex(0) // b, no cursor id
		if r, _ := v.CursorRow(); r.Msg.ID != "b" {
			t.Fatalf("CursorRow = %s, want b", r.Msg.ID)
		}
		if got := v.CursorRowIndex(); got != 0 {
			t.Fatalf("CursorRowIndex = %d, want 0", got)
		}
	})
	t.Run("RevealMsg", func(t *testing.T) {
		v := filterFixture(t)
		v.SetCursorIndex(0)
		if i := v.RevealMsg("c"); i != 1 {
			t.Fatalf("RevealMsg = %d, want filtered index 1", i)
		}
		if got := v.CursorRowIndex(); got != 1 {
			t.Fatalf("CursorRowIndex after RevealMsg = %d, want 1", got)
		}
	})
}

// TestFilterRowsNotRewritten pins that a rebuild under a changed filter
// allocates fresh rows: a slice handed out earlier keeps its content (the
// index row cache keys on row addresses, so in-place reuse painted stale
// lines).
func TestFilterRowsNotRewritten(t *testing.T) {
	v := filterFixture(t)
	before := v.Rows() // [b c]
	v.SetFilter("zz")
	if after := v.Rows(); len(after) != 1 || after[0].Msg.ID != "c" {
		t.Fatalf("narrowed rows wrong: %+v", after)
	}
	if before[0].Msg.ID != "b" {
		t.Fatalf("an earlier Rows() slice was rewritten in place: %s", before[0].Msg.ID)
	}
}

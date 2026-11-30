// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// TestFilterRepaintAfterNarrowing pins that narrowing the live filter
// repaints the new rows: the row cache must not replay the previous
// result's lines.
func TestFilterRepaintAfterNarrowing(t *testing.T) {
	m := stubModel()
	m.width, m.height = 100, 24
	m = press(t, m, "F")
	m = press(t, m, "o") // both rows match
	if first := stripANSI(m.View()); !strings.Contains(first, "Ann") || !strings.Contains(first, "Bob") {
		t.Fatalf("setup: both rows must paint:\n%s", first)
	}
	m = press(t, m, "b") // "ob": Bob only
	if out := stripANSI(m.View()); !strings.Contains(out, "Bob") || strings.Contains(out, "Ann") {
		t.Fatalf("stale rows after narrowing (%d rows):\n%s", len(m.rows), out)
	}
}

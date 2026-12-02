// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"testing"

	"github.com/gdamore/tcell/v3"
)

// TestProbeSixel reports the sixel bit Init negotiates on a real terminal.
// Gated on NOTMUTT_PROBE_SIXEL=1 (it grabs the controlling terminal).
func TestProbeSixel(t *testing.T) {
	if os.Getenv("NOTMUTT_PROBE_SIXEL") != "1" {
		t.Skip("set NOTMUTT_PROBE_SIXEL=1 to probe the terminal's negotiated sixel support")
	}
	s, err := tcell.NewScreen()
	if err != nil {
		t.Fatalf("NewScreen: %v", err)
	}
	if err := s.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Logf("Sixel() = %v", s.Capabilities().Sixel)
}

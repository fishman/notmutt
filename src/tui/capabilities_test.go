package tui

import (
	"testing"

	"github.com/gdamore/tcell/v3"
)

// TestCapabilityHas pins the vendored tcell patch's Has semantics the
// image detection relies on (patches/0001).
func TestCapabilityHas(t *testing.T) {
	c := tcell.Capabilities{Clipboard: true, Sixel: true}
	cases := []struct {
		name string
		got  bool
		want bool
	}{
		{"single set", c.Has(tcell.Capabilities{Sixel: true}), true},
		{"single unset", c.Has(tcell.Capabilities{Mouse: true}), false},
		{"all set", c.Has(tcell.Capabilities{Clipboard: true, Sixel: true}), true},
		{"one of two unset", c.Has(tcell.Capabilities{Clipboard: true, Mouse: true}), false},
		{"none requested", c.Has(tcell.Capabilities{}), true},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}

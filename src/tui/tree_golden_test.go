// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"notmutt/config"
	"notmutt/core"
)

// treeFixture builds the 30-message thread in creation (preorder) order,
// so timestamps rise down the asc rows and desc reads newest-first.
func treeFixture() *core.Thread {
	var msgs []*core.Message
	var grow func(id string, depth int, refs []string)
	grow = func(id string, depth int, refs []string) {
		msgs = append(msgs, &core.Message{ID: id, Subject: id, Timestamp: int64(len(msgs) + 1), References: refs})
		if depth == 7 {
			return
		}
		kids := []string{"a"}
		if depth+1 == 2 || depth+1 == 4 || depth+1 == 6 {
			kids = []string{"a", "b"}
		}
		for _, k := range kids {
			grow(id+k, depth+1, append(slices.Clone(refs), id))
		}
	}
	grow("B", 0, nil)
	return core.NewThread("t1", msgs)
}

// treeCases: the goldens come from an independent geometric oracle (a
// vertical spans the rows between a sibling group's first and last marker),
// not from treePrefix. Fixture: depth 0..7, two children at levels 2, 4, 6;
// windowed cases start at row 10 of 30.
var treeCases = []struct {
	name         string
	desc, window bool
	want         []string
}{
	{"asc-full", false, false, []string{
		"+ ",
		"`-",
		"  |-",
		"  | `-",
		"  |   |-",
		"  |   | `-",
		"  |   |   |-",
		"  |   |   | `-",
		"  |   |   `-",
		"  |   |     `-",
		"  |   `-",
		"  |     `-",
		"  |       |-",
		"  |       | `-",
		"  |       `-",
		"  |         `-",
		"  `-",
		"    `-",
		"      |-",
		"      | `-",
		"      |   |-",
		"      |   | `-",
		"      |   `-",
		"      |     `-",
		"      `-",
		"        `-",
		"          |-",
		"          | `-",
		"          `-",
		"            `-",
	}},
	{"desc-full", true, false, []string{
		"            /-",
		"          /-",
		"          | /-",
		"          |-",
		"        /-",
		"      /-",
		"      |     /-",
		"      |   /-",
		"      |   | /-",
		"      |   |-",
		"      | /-",
		"      |-",
		"    /-",
		"  /-",
		"  |         /-",
		"  |       /-",
		"  |       | /-",
		"  |       |-",
		"  |     /-",
		"  |   /-",
		"  |   |     /-",
		"  |   |   /-",
		"  |   |   | /-",
		"  |   |   |-",
		"  |   | /-",
		"  |   |-",
		"  | /-",
		"  |-",
		"/-",
		"+ ",
	}},
	{"asc-window", false, true, []string{
		"|   `-",
		"|     `-",
		"|       |-",
		"|       | `-",
		"|       `-",
		"|         `-",
		"`-",
		"  `-",
		"    |-",
		"    | `-",
	}},
	{"desc-window", true, true, []string{
		"    | /-",
		"    |-",
		"  /-",
		"/-",
		"|         /-",
		"|       /-",
		"|       | /-",
		"|       |-",
		"|     /-",
		"|   /-",
	}},
}

// treeView builds the fixture view: windowed cases start at row 10 of 30,
// a non-empty filter narrows it by subject.
func treeView(t *testing.T, desc, window bool, filter string) *core.View {
	t.Helper()
	v := core.NewView("inbox", "tag:inbox")
	v.MergeThreads([]*core.Thread{treeFixture()})
	v.SetMsgDesc(desc)
	if window {
		v.SetWindowBudget(10)
		if !v.SlideWindow("t1", 10) {
			t.Fatal("window did not slide")
		}
	}
	v.SetFilter(filter) // after the slide: a slid window must give way too
	return v
}

var asciiGlyphs = config.Glyphs{Tree: "+ ", TreeChild: "| ", TreeBranch: "|-", TreeLeaf: "`-", TreeLeafDesc: "/-"}

// treePrefixes renders the fixture's message rows through treePrefix.
func treePrefixes(t *testing.T, desc, window bool) []string {
	t.Helper()
	var got []string
	for _, r := range treeView(t, desc, window, "").Rows() {
		if r.Msg != nil {
			got = append(got, treePrefix(r, asciiGlyphs))
		}
	}
	return got
}

// TestTreePrefix pins the rendered tree runs for asc/desc, full and
// windowed (a mid-thread window rebases on its shallowest row, keeping the
// visible ancestors' columns), plus glyph/vertical consistency: a marker is
// a branch iff its line continues to the adjacent row away from the parent
// (below in asc, above in desc - desc children stack over the parent).
func TestTreePrefix(t *testing.T) {
	for _, tc := range treeCases {
		t.Run(tc.name, func(t *testing.T) {
			rows := treePrefixes(t, tc.desc, tc.window)
			if !slices.Equal(rows, tc.want) {
				t.Errorf("treePrefix rows differ\ngot:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(tc.want, "\n"))
			}
			step := 1
			if tc.desc {
				step = -1
			}
			for i, p := range rows {
				if p == "+ " {
					continue // thread root marker
				}
				c, adj := len(p)-2, i+step
				continues := adj >= 0 && adj < len(rows) && c < len(rows[adj]) && rows[adj][c] != ' '
				if branch := p[c:] == "|-"; branch != continues {
					t.Errorf("row %d %q: branch=%v but line continues=%v", i, p, branch, continues)
				}
			}
		})
	}
}

// TestFilteredIndexHasNoTree pins that a filtered index renders flat: no
// tree glyphs, no ghost rows, even with a window budget the matches exceed.
func TestFilteredIndexHasNoTree(t *testing.T) {
	for _, desc := range []bool{false, true} {
		v := treeView(t, desc, true, "aaa") // 19 matches > the 10-row budget
		rows := v.Rows()
		if len(rows) != 19 {
			t.Fatalf("desc=%v: want the 19 matches, got %d", desc, len(rows))
		}
		for i, r := range rows {
			if p := treePrefix(r, asciiGlyphs); r.Ghost || p != "" {
				t.Fatalf("desc=%v row %d: want a flat row, got ghost=%v prefix %q", desc, i, r.Ghost, p)
			}
		}
	}
}

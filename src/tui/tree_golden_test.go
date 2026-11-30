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
		msgs = append(msgs, &core.Message{ID: id, Timestamp: int64(len(msgs) + 1), References: refs})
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

// treePrefixes renders the fixture's message rows through treePrefix.
func treePrefixes(t *testing.T, desc, window bool) []string {
	t.Helper()
	g := config.Glyphs{Tree: "+ ", TreeChild: "| ", TreeBranch: "|-", TreeLeaf: "`-", TreeLeafDesc: "/-"}
	v := core.NewView("inbox", "tag:inbox")
	v.MergeThreads([]*core.Thread{treeFixture()})
	v.SetMsgDesc(desc)
	if window {
		v.SetWindowBudget(10)
		if !v.SlideWindow("t1", 10) {
			t.Fatal("window did not slide")
		}
	}
	var got []string
	for _, r := range v.Rows() {
		if r.Msg != nil {
			got = append(got, treePrefix(r, g))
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

// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"notmutt/config"
	"notmutt/core"
)

func TestResolveFromConfig(t *testing.T) {
	st := ResolveStyles(config.Theme{Default: "dark", Variants: map[string]config.StyleTable{
		"dark": {Status: config.Style{Fg: "base0A"}},
	}}, config.Palette{Base: map[string]string{"base00": "#21252b", "base05": "#abb2bf", "base0A": "#e5c07b"}})
	if !strings.Contains(st.Status.Render("x"), "38;2;229;192;123") {
		t.Fatalf("status fg must resolve through the base palette: %q", st.Status.Render("x"))
	}
}

func TestRowStyled(t *testing.T) {
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox"},
	}}
	out := renderRow(1, row, DefaultStyles(), config.Default().UI, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone)
	if !strings.Contains(out, "\x1b[38;2;97;175;239m") { // onedark author blue #61afef
		t.Fatalf("author slot must carry its style:\n%q", out)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("subject missing:\n%q", out)
	}
}

func TestPadRow(t *testing.T) {
	st := DefaultStyles()
	out := padRow("x", 5, st.Indicator)
	if runewidth.StringWidth(stripANSI(out)) != 5 {
		t.Fatalf("padRow must produce exactly 5 visible cells: %q", out)
	}
	// lipgloss merges fg+bg into one CSI; assert the indicator
	// background rgb (#e5c07b) is present on the padded line
	if !strings.Contains(out, "48;2;229;192;123") {
		t.Fatalf("outer style must color the padding: %q", out)
	}
}

// TestRowCollapsedMarker pins the collapsed-thread indicator: the
// C-collapsed row renders the tree glyph plus the hidden-row count in
// the [index.collapsed] style (bold yellow), so a collapsed thread is
// never mistaken for a plain thread root.
func TestRowCollapsedMarker(t *testing.T) {
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"replied", "inbox"},
	}, Count: 5, Collapsed: true}
	st := DefaultStyles()
	ui := config.Default().UI
	out := renderRow(1, row, st, ui, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone)
	want := ui.Glyphs.Tree + "4"
	if !strings.Contains(stripANSI(out), want) {
		t.Fatalf("the collapsed row must show the tree glyph plus the hidden count %q: %q", want, out)
	}
	if !strings.Contains(out, "229;192;123") { // base0A yellow: the collapsed style
		t.Fatalf("the collapse marker must render in the collapsed style: %q", out)
	}
	// an expanded thread root carries no marker: same row shape without
	// the collapsed flag stays a plain root
	row.Collapsed = false
	plain := renderRow(1, row, st, ui, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone)
	if strings.Contains(stripANSI(plain), want) {
		t.Fatalf("an expanded root must not show the collapse marker: %q", plain)
	}
}

func styledRow() string {
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox"},
	}}
	return renderRow(1, row, DefaultStyles(), config.Default().UI, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone)
}

// TestRowMarkTintsSubject pins the thread-position mark on the row:
// the marked message's subject run (and its tree indicator) opens
// with the tint style, the fixed slots keep their own colors.
func TestRowMarkTintsSubject(t *testing.T) {
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox"},
	}}
	st := DefaultStyles()
	ui := config.Default().UI
	acc := config.Default().AccountTags()
	out := renderRow(1, row, st, ui, 1, 0, false, acc, "", core.MarkOther)
	if !strings.Contains(out, st.sgr.pagerOther.open+"hello") {
		t.Fatalf("the marked subject must open with the tint: %q", out)
	}
	if !strings.Contains(out, "38;2;229;192;123") { // base0A: the date slot keeps its color
		t.Fatalf("the fixed slots must keep their colors: %q", out)
	}
	plain := renderRow(1, row, st, ui, 1, 0, false, acc, "", core.MarkNone)
	if strings.Contains(plain, st.sgr.pagerOther.open) {
		t.Fatalf("an unmarked row must not tint: %q", plain)
	}
}

// TestRowSelectedMarker pins the cursor row look: the row keeps its
// slot styles, and the selection is the cursor marker cell (config
// glyph, indicator-styled) at the line start.
func TestRowSelectedMarker(t *testing.T) {
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox"},
	}}
	out := renderRow(1, row, DefaultStyles(), config.Default().UI, 1, 0, true, config.Default().AccountTags(), "", core.MarkNone)
	if !strings.HasPrefix(out, "\x1b[38;2;33;37;43;48;2;229;192;123m▌") { // indicator fg #21252b + bg on the marker
		t.Fatalf("cursor marker must carry the indicator style: %q", out)
	}
	if !strings.Contains(out, "38;2;97;175;239") { // author blue #61afef
		t.Fatalf("slot colors must survive on the selected row: %q", out)
	}
	// the marker cell reserves its column on unselected rows, so the line never shifts when the cursor moves
	plain := renderRow(1, row, DefaultStyles(), config.Default().UI, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone)
	if !strings.HasPrefix(stripANSI(plain), " ") {
		t.Fatalf("the marker cell must reserve its column on unselected rows: %q", plain)
	}
}

// TestRowAuthorUnquoted pins the author display: the walk carries the
// raw From header (`"Name" <a@b>`), and the index row shows the name
// without the RFC 5322 quoting; a bare address renders the address.
func TestRowAuthorUnquoted(t *testing.T) {
	if got := displayAuthor(`"Reza Jelveh" <reza@jelveh.me>`); got != "Reza Jelveh" {
		t.Fatalf("quoted name = %q", got)
	}
	if got := displayAuthor("reza@jelveh.me"); got != "reza@jelveh.me" {
		t.Fatalf("bare address = %q", got)
	}
	if got := displayAuthor("not an address"); got != "not an address" {
		t.Fatalf("unparseable = %q", got)
	}
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: `"Reza Jelveh" <reza@jelveh.me>`, Subject: "hello", Tags: []string{"inbox"},
	}}
	out := stripANSI(renderRow(1, row, DefaultStyles(), config.Default().UI, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone))
	if !strings.Contains(out, "Reza Jelveh") || strings.Contains(out, `"Reza`) {
		t.Fatalf("the row must show the unquoted name: %q", out)
	}
}

// TestRowTagIconDisabled pins show-icons = false: mapped tags render their names, the attachment marker falls back to the plain text marker.
func TestRowTagIconDisabled(t *testing.T) {
	ui := config.Default().UI
	ui.Tags.ShowIcons = false
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"attachment", "inbox"},
	}}
	out := stripANSI(renderRow(1, row, DefaultStyles(), ui, 1, 5, false, config.Default().AccountTags(), "", core.MarkNone))
	if !strings.HasPrefix(out, " 1    A ") {
		t.Fatalf("attachment marker must fall back to text when icons are off: %q", out)
	}
	// tag names render in full next to the sender, never truncated to a glyph-slot width; the tag slot pads tagless rows to the page width
	if !strings.Contains(out, "inbox") || strings.Contains(out, "📥") || strings.Index(out, "inbox") > strings.Index(out, "hello") {
		t.Fatalf("tag names must render in full before the subject when icons are off: %q", out)
	}
}

// TestRowFlagSlot pins the row-start marker slots: replied owns a flag
// letter (R, mutt's index flags) and never repeats in the tag slot;
// signed renders the lock icon in its own slot right after the
// attachment slot, the slot reserving its cells on rows without it.
func TestRowFlagSlot(t *testing.T) {
	if got := flagChars([]string{"unread", "replied", "signed", "forwarded", "deleted"}); got != "NRFD" {
		t.Fatalf("flag letters: %q", got)
	}
	ui := config.Default().UI
	st := DefaultStyles()
	acc := config.Default().AccountTags()
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"replied", "signed", "work"},
	}}
	out := stripANSI(renderRow(1, row, st, ui, 1, 4, false, acc, "", core.MarkNone))
	if !strings.HasPrefix(out, " 1 R ") {
		t.Fatalf("flags slot must show replied: %q", out)
	}
	if !strings.Contains(out, "🔒") || strings.Index(out, "🔒") > strings.Index(out, "25/08/14") {
		t.Fatalf("signed lock must sit at the row start before the date: %q", out)
	}
	if strings.Contains(out, "replied") || strings.Contains(out, "signed") {
		t.Fatalf("marker tags must not repeat in the tag slot: %q", out)
	}
	// the signed slot reserves its cells: a row without the tag keeps the date column in place
	plain := stripANSI(renderRow(1, core.Row{Msg: &core.Message{
		ID: "m2", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"work"},
	}}, st, ui, 1, 4, false, acc, "", core.MarkNone))
	col := func(s string) int { return runewidth.StringWidth(s[:strings.Index(s, "25/08/14")]) }
	if col(out) != col(plain) {
		t.Fatalf("the signed slot must reserve width:\n%q\n%q", out, plain)
	}
}

// TestRowTagIcon pins the icons dict (ui.tags.icons): a mapped tag renders its icon instead of its name, and the attachment marker renders only in the row-start attachment slot - never repeated in the tag slot.
func TestRowTagIcon(t *testing.T) {
	ui := config.Default().UI
	ui.Tags.Icons = map[string]string{"attachment": "x", "inbox": "y", "newsletter": "z"}
	row := core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"attachment", "inbox"},
	}}
	out := stripANSI(renderRow(1, row, DefaultStyles(), ui, 1, 1, false, config.Default().AccountTags(), "", core.MarkNone))
	// number + blank flags slot precede the attachment slot; the icon must sit before the date column, not in the tag slot
	if !strings.HasPrefix(out, " 1    x ") {
		t.Fatalf("attachment icon must open the row (row-start slot): %q", out)
	}
	if strings.Contains(out, "attachment") {
		t.Fatalf("attachment tag must not repeat in the tag slot: %q", out)
	}
	// the mapped icon sits in the tag slot right after the sender and before the subject
	if !strings.Contains(out, "y") || strings.Index(out, "y") > strings.Index(out, "hello") {
		t.Fatalf("mapped tag icon missing from the tag slot: %q", out)
	}
	// two mapped icons: natural width, one separator space - neither icons nor names carry fixed padding (a padded cell would leave gaps between glyphs)
	row.Msg.Tags = []string{"inbox", "newsletter"}
	glyphs := stripANSI(renderRow(1, row, DefaultStyles(), ui, 1, 3, false, config.Default().AccountTags(), "", core.MarkNone))
	if !strings.Contains(glyphs, "y z") || strings.Contains(glyphs, "y  z") {
		t.Fatalf("icons must join with a single space: %q", glyphs)
	}
	// the attachment slot reserves 2 cells: a double-width icon (the paperclip) must not shift the date column vs a row without one
	plain := stripANSI(renderRow(1, core.Row{Msg: &core.Message{
		ID: "m2", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox"},
	}}, DefaultStyles(), ui, 1, 3, false, config.Default().AccountTags(), "", core.MarkNone))
	if strings.Index(out, "25/08/14") != strings.Index(plain, "25/08/14") {
		t.Fatalf("attachment icon shifted the date column:\n%q\n%q", out, plain)
	}
}

// TestRowTagSlotAlignsPage pins the per-page tag slot (the number-slot
// pattern): the widest tag run on the page sets the slot width; rows
// without tags reserve it, so the subject column aligns across the
// page.
func TestRowTagSlotAlignsPage(t *testing.T) {
	ui := config.Default().UI
	ui.Tags.ShowIcons = false // names only: "inbox work" is 10 cells wide
	st := DefaultStyles()
	acc := config.Default().AccountTags()
	wide := renderRow(1, core.Row{Msg: &core.Message{
		ID: "m1", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox", "work"},
	}}, st, ui, 1, 10, false, acc, "", core.MarkNone)
	none := renderRow(2, core.Row{Msg: &core.Message{
		ID: "m2", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello",
	}}, st, ui, 1, 10, false, acc, "", core.MarkNone)
	if si := strings.Index(stripANSI(wide), "hello"); si != strings.Index(stripANSI(none), "hello") {
		t.Fatalf("the subject column must align on the page:\n%q\n%q", wide, none)
	}
	// a wider page widens the slot: a 13-cell run re-aligns the next page
	wide13 := renderRow(1, core.Row{Msg: &core.Message{
		ID: "m3", ThreadID: "t1", Timestamp: 1755150000,
		Author: "Ann", Subject: "hello", Tags: []string{"inbox", "newsletter"},
	}}, st, ui, 1, 13, false, acc, "", core.MarkNone)
	if !strings.Contains(wide13, "hello") {
		t.Fatalf("the wider run must render in full: %q", wide13)
	}
}

// TestPadRowTruncates pins the common production path: rows render wider
// than the terminal (the fixed slots sum to ~90 cells on an 80-wide
// terminal), so padRow must cut to exactly w visible cells with the row
// style's background still reaching the trailing cells.
func TestPadRowTruncates(t *testing.T) {
	st := DefaultStyles()
	out := padRow(styledRow(), 40, st.Indicator)
	if w := runewidth.StringWidth(stripANSI(out)); w != 40 {
		t.Fatalf("padRow truncated to %d cells, want 40: %q", w, out)
	}
	// the trailing cells of the truncated row must carry the indicator background, not the terminal default
	if !strings.Contains(out, "48;2;229;192;123") {
		t.Fatalf("indicator background missing from truncated row: %q", out)
	}
}

// TestPadRowTruncatesWellFormed pins a cut that lands right after a
// slot reset at 5 cells: a broken cut (partial SGR sequence on the
// wire) would corrupt the terminal state.
func TestPadRowTruncatesWellFormed(t *testing.T) {
	st := DefaultStyles()
	out := padRow(styledRow(), 5, st.Indicator)
	if w := runewidth.StringWidth(stripANSI(out)); w != 5 {
		t.Fatalf("visible width %d, want 5: %q", w, out)
	}
	for i := 0; i < len(out); i++ {
		if out[i] != '\x1b' {
			continue
		}
		if i+1 >= len(out) || out[i+1] != '[' {
			t.Fatalf("ESC not starting a CSI at %d: %q", i, out)
		}
		if j := strings.IndexByte(out[i+2:], 'm'); j < 0 {
			t.Fatalf("unterminated CSI at %d: %q", i, out)
		}
	}
}

// TestRenderTreeGlyphs pins the tree run (R3): the root marker on a
// thread with children, the branch/leaf markers below the root, the
// conditional indent (a vertical only under a sibling), and zero-width
// prefixes for stubs and single messages.
func TestRenderTreeGlyphs(t *testing.T) {
	base := func() core.Row {
		return core.Row{Msg: &core.Message{ID: "m1", ThreadID: "t1", Timestamp: 1755150000, Author: "Ann", Subject: "hello"}}
	}
	ui := config.Default().UI
	ui.Glyphs.Tree, ui.Glyphs.TreeChild, ui.Glyphs.TreeBranch, ui.Glyphs.TreeLeaf = "+ ", "| ", "|-", "`-" // the ascii preset
	render := func(r core.Row) string {
		return stripANSI(renderRow(1, r, DefaultStyles(), ui, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone))
	}
	if got := render(base()); strings.Contains(got, "+ ") {
		t.Fatalf("a single message renders no tree glyph: %q", got)
	}
	root := base()
	root.Count = 3
	if got := render(root); !strings.Contains(got, "+ ") {
		t.Fatalf("a thread root renders the root marker: %q", got)
	}
	branch := base()
	branch.Depth, branch.Count, branch.Siblings = 1, 3, []bool{true}
	if got := render(branch); !strings.Contains(got, "|-") {
		t.Fatalf("a depth-1 branch renders the branch marker: %q", got)
	}
	leaf := base()
	leaf.Depth, leaf.Count, leaf.Siblings = 1, 3, []bool{false}
	if got := render(leaf); !strings.Contains(got, "`-") {
		t.Fatalf("a depth-1 leaf renders the leaf marker: %q", got)
	}
	top := core.Row{Ghost: true, ThreadID: "t1", MoreTop: 7}
	if got := render(top); !strings.Contains(got, "+7 more") {
		t.Fatalf("a top overflow ghost renders the hidden-above count: %q", got)
	}
	top.MoreTop, top.More = 0, 5
	if got := render(top); !strings.Contains(got, "+5 more") {
		t.Fatalf("a bottom overflow ghost still renders: %q", got)
	}
	under := base()
	under.Depth, under.Count, under.Siblings = 2, 3, []bool{false, true}
	if got := render(under); !strings.Contains(got, "| `-") {
		t.Fatalf("a row under a sibling renders the vertical indent: %q", got)
	}
	last := base()
	last.Depth, last.Count, last.Siblings = 2, 3, []bool{false, false}
	if got := render(last); strings.Contains(got, "|") {
		t.Fatalf("a row under a last child drops the vertical indent: %q", got)
	}
	// neomutt's pfx order: the verticals fill from the nearest ancestor - the depth-3 row under a last child of a siblinged node keeps its vertical at column 0 (the grandparent's level), not under the leaf
	deep := base()
	deep.Depth, deep.Count, deep.Siblings = 3, 4, []bool{false, false, true}
	if got := render(deep); !strings.Contains(got, "|   `-hello") {
		t.Fatalf("depth-3 ancestors must draw nearest-outward: %q", got)
	}
	// a depth-9 row must draw its verticals from the shallow ancestors - the ones displayed at those columns, never the deep ones: the depth-1 node (chain tail) has a next sibling, so the vertical sits at column 0, not under a deep branch
	deep9 := base()
	deep9.Depth, deep9.Count = 9, 10
	deep9.Siblings = []bool{false, false, false, false, false, false, false, false, true}
	if got := render(deep9); !strings.Contains(got, "|               `-hello") {
		t.Fatalf("deep rows must index the shallow ancestors: %q", got)
	}
	stub := base()
	stub.Count = 1 // the summary stub carries the thread count but no tree
	if got := render(stub); strings.Contains(got, "+ ") {
		t.Fatalf("a single-row thread renders no tree glyph: %q", got)
	}
	// the tree run is prepended in the subject slot: the prefix flows directly into the title, and the subject moves with the indent - no column alignment involved
	if got := render(under); !strings.Contains(got, "| `-hello") {
		t.Fatalf("the tree run must sit inside the subject slot: %q", got)
	}
	cell := func(s string) int {
		return runewidth.StringWidth(s[:strings.Index(s, "hello")])
	}
	if c0, c1, c2 := cell(render(base())), cell(render(branch)), cell(render(under)); !(c0 < c1 && c1 < c2) {
		t.Fatalf("the subject must move with the thread indent: %d %d %d\n%q\n%q\n%q", c0, c1, c2, render(base()), render(branch), render(under))
	}
}

// TestRowMoreIndicator pins the overflow row (the page move scrolls
// through a windowed thread's hidden tail): the ghost row renders the
// hidden count in the subject slot, and a real windowed row keeps its
// count off the line.
func TestRowMoreIndicator(t *testing.T) {
	render := func(r core.Row) string {
		return stripANSI(renderRow(1, r, DefaultStyles(), config.Default().UI, 1, 0, false, config.Default().AccountTags(), "", core.MarkNone))
	}
	ind := core.Row{Ghost: true, ThreadID: "t1", More: 30}
	if got := render(ind); !strings.Contains(got, "+30 more") {
		t.Fatalf("the overflow indicator must render the hidden count: %q", got)
	}
	windowed := core.Row{Msg: &core.Message{ID: "m10", ThreadID: "t1", Timestamp: 1755150000, Author: "Ann", Subject: "hello"}, More: 20}
	if got := render(windowed); strings.Contains(got, "+20") || !strings.Contains(got, "hello") {
		t.Fatalf("a real windowed row keeps its count off the line: %q", got)
	}
}

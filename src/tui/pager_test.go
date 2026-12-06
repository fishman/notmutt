// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"

	"notmutt/core"
)

// TestPagerSMIME pins the R10 verdict banner: a valid signature prepends a
// green (OK) line naming the signer; a failed verify prepends a red line with
// the reason; an unsigned message adds nothing.
func TestPagerSMIME(t *testing.T) {
	cases := []struct {
		name string
		sm   *core.SMIMEStatus
		want string
		ok   bool
	}{
		{"valid", &core.SMIMEStatus{Present: true, Valid: true, Signer: "alpha@example.com"}, "[S/MIME] valid signature from alpha@example.com", true},
		{"revoked", &core.SMIMEStatus{Present: true, Valid: true, Signer: "alpha@example.com", Checked: true, Revoked: true}, "[S/MIME] valid signature from alpha@example.com (revoked)", true},
		{"error", &core.SMIMEStatus{Present: true, Err: "no roots"}, "[S/MIME] could not verify: no roots", false},
	}
	for _, c := range cases {
		p := newPager("", "", []core.Line{{Text: "body"}})
		p.setSMIME(c.sm)
		first := p.lines[0]
		if first.Text != c.want {
			t.Errorf("%s: banner = %q, want %q", c.name, first.Text, c.want)
		}
		if first.Kind != core.LineSecurity || first.OK != c.ok {
			t.Errorf("%s: banner kind=%v ok=%v, want LineSecurity ok=%v", c.name, first.Kind, first.OK, c.ok)
		}
	}
	p := newPager("", "", []core.Line{{Text: "body"}})
	p.setSMIME(nil)
	if len(p.lines) != 1 || p.lines[0].Text != "body" {
		t.Fatal("unsigned message must add no banner")
	}
}

func TestPagerPGP(t *testing.T) {
	for _, c := range []struct {
		status *core.PGPStatus
		want   string
		ok     bool
	}{
		{&core.PGPStatus{Encrypted: true}, "[PGP] encrypted message", true},
		{&core.PGPStatus{Signed: true, Valid: true, Signer: "alpha@example.com"}, "[PGP] valid signature from alpha@example.com", true},
		{&core.PGPStatus{Signed: true, Err: "badsig"}, "[PGP] could not verify: badsig", false},
	} {
		p := newPager("", "", []core.Line{{Text: "body"}})
		p.setPGP(c.status)
		if got := p.lines[0]; got.Text != c.want || got.OK != c.ok {
			t.Fatalf("banner = %#v, want %q ok=%t", got, c.want, c.ok)
		}
	}
}

// markdownTexts is the row text of a rendered summary, in order.
func markdownTexts(lines []core.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

// TestMarkdownWraps pins word wrap: rows fit the width and keep every
// word in order.
func TestMarkdownWraps(t *testing.T) {
	const width = 12
	want := []string{"The quick", "brown fox", "jumps over", "the lazy dog"}
	lines := markdownLines("The quick brown fox jumps over the lazy dog", width)
	got := markdownTexts(lines)
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for i, l := range lines {
		if w := runewidth.StringWidth(l.Text); w > width {
			t.Errorf("row %d %q exceeds width %d", i, l.Text, width)
		}
	}
}

// TestMarkdownInlineMarkup pins that emphasis becomes styled runs and the
// markup characters are consumed.
func TestMarkdownInlineMarkup(t *testing.T) {
	lines := markdownLines("**Next steps:** the *plan* is `x`", 0)
	if len(lines) != 1 || lines[0].Text != "Next steps: the plan is x" {
		t.Fatalf("lines = %+v", lines)
	}
	var bold, italic strings.Builder
	for _, r := range lines[0].Runs {
		if r.Attrs&core.AttrBold != 0 {
			bold.WriteString(r.Text)
		}
		if r.Attrs&core.AttrItalic != 0 {
			italic.WriteString(r.Text)
		}
	}
	if strings.ReplaceAll(bold.String(), " ", "") != "Nextsteps:" || italic.String() != "plan" {
		t.Fatalf("bold %q italic %q, runs %+v", bold.String(), italic.String(), lines[0].Runs)
	}
}

// TestMarkdownBlocks pins headings, bullets, nested bullets, numbered
// items and the blank rows between blocks.
func TestMarkdownBlocks(t *testing.T) {
	src := "## Summary\n\n- one\n- two\n  - nested\n\n1. first"
	want := []string{"Summary", "", "• one", "• two", "  • nested", "", "1. first"}
	lines := markdownLines(src, 40)
	if got := markdownTexts(lines); !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	if lines[0].Runs[0].Attrs&core.AttrBold == 0 {
		t.Fatalf("heading must be bold: %+v", lines[0].Runs)
	}
}

// TestMarkdownQuoteAndCode pins the quote bar (quote depth colors the row)
// and that code rows keep their text unwrapped.
func TestMarkdownQuoteAndCode(t *testing.T) {
	src := "> quoted line\n\n```\nx := 1\n```"
	lines := markdownLines(src, 40)
	want := []string{"│ quoted line", "", "    x := 1"}
	if got := markdownTexts(lines); !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	if lines[0].Quoted != 1 {
		t.Fatalf("quote depth = %d, want 1", lines[0].Quoted)
	}
}

// TestMarkdownHardWrapsLongWord pins that a word wider than the row breaks
// on rune boundaries without losing text.
func TestMarkdownHardWrapsLongWord(t *testing.T) {
	const width = 5
	lines := markdownLines("supercalifragilistic", width)
	var joined string
	for i, l := range lines {
		if w := runewidth.StringWidth(l.Text); w > width {
			t.Errorf("row %d %q exceeds width %d", i, l.Text, width)
		}
		joined += l.Text
	}
	if joined != "supercalifragilistic" {
		t.Fatalf("hard-break reassembly = %q", joined)
	}
}

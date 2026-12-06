// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"notmutt/core"
)

// summaryMarkdown parses the AI summary's Markdown (GFM: tables,
// strikethrough, task lists). Rendering is ours - goldmark only parses,
// the output is pager lines with styled runs, never HTML.
var summaryMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// markdownLines renders an AI summary's Markdown source as pager lines,
// wrapped to width display cells (width <= 0: no wrap). Markup is
// consumed: headings and emphasis become bold/italic runs, list markers
// become bullets or numbers, block quotes carry the quote color, and
// code blocks keep their text indented.
func markdownLines(src string, width int) []core.Line {
	r := &mdRender{src: []byte(src), width: width}
	doc := summaryMarkdown.Parser().Parse(text.NewReader(r.src))
	r.blocks(doc, "", 0)
	for n := len(r.lines); n > 0 && isBlankLine(r.lines[n-1]); n-- {
		r.lines = r.lines[:n-1]
	}
	return r.lines
}

// mdRender accumulates the pager lines of one document.
type mdRender struct {
	src   []byte
	width int
	lines []core.Line
}

// mdTok is one inline token: a text span with its emphasis, or a break.
// brk 1 is a breakable space (a soft line break), 2 a hard line break.
type mdTok struct {
	text  string
	attrs core.LineAttrs
	brk   int
}

// srune is one rune of a line with its emphasis; a line is built rune
// by rune so runs split only where the emphasis changes.
type srune struct {
	r rune
	a core.LineAttrs
}

const mdUnbounded = 1 << 30

func isBlankLine(l core.Line) bool {
	return strings.Trim(l.Text, " │") == ""
}

// blank separates blocks: one empty row, carrying the quote prefix so a
// quote stays one unbroken bar. Consecutive blanks collapse.
func (r *mdRender) blank(prefix string, quoted int) {
	if len(r.lines) == 0 || isBlankLine(r.lines[len(r.lines)-1]) {
		return
	}
	r.lines = append(r.lines, core.Line{Text: strings.TrimRight(prefix, " "), Kind: core.LineBody, Quoted: quoted})
}

// raw appends one unwrapped row (code and rules keep their shape).
func (r *mdRender) raw(text string, quoted int) {
	r.lines = append(r.lines, core.Line{Text: text, Kind: core.LineBody, Quoted: quoted})
}

// blocks renders the block children of n. indent prefixes every row
// (list nesting, quote bars); quoted is the block-quote depth.
func (r *mdRender) blocks(n ast.Node, indent string, quoted int) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			r.blank(indent, quoted)
			r.para(c, indent, indent, quoted, 0)
		case *ast.Heading:
			r.blank(indent, quoted)
			r.para(c, indent, indent, quoted, core.AttrBold)
		case *ast.List:
			r.blank(indent, quoted)
			r.list(t, indent, quoted)
		case *ast.Blockquote:
			r.blank(indent, quoted)
			r.blocks(c, indent+"│ ", min(quoted+1, 5))
		case *ast.FencedCodeBlock, *ast.CodeBlock, *ast.HTMLBlock:
			r.blank(indent, quoted)
			r.code(c, indent, quoted)
		case *extast.Table:
			r.blank(indent, quoted)
			r.table(t, indent, quoted)
		case *ast.ThematicBreak:
			r.blank(indent, quoted)
			r.raw(indent+strings.Repeat("─", max(1, r.wrapWidth()-runewidth.StringWidth(indent))), quoted)
		default:
			// a table row or cell, or another inline-only container
			if fc := c.FirstChild(); fc != nil && fc.Type() == ast.TypeInline {
				r.blank(indent, quoted)
				r.para(c, indent, indent, quoted, 0)
			} else {
				r.blocks(c, indent, quoted)
			}
		}
	}
}

// table renders each row on one line, cells joined by a bar; the header
// row is bold.
func (r *mdRender) table(t *extast.Table, indent string, quoted int) {
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		var attrs core.LineAttrs
		if _, ok := row.(*extast.TableHeader); ok {
			attrs = core.AttrBold
		}
		var toks []mdTok
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			if len(toks) > 0 {
				toks = append(toks, mdTok{text: " │ ", attrs: attrs})
			}
			r.inline(cell, attrs, &toks)
		}
		r.wrap(toks, indent, indent, quoted)
	}
}

// list renders a list; each item's first paragraph carries the bullet
// and continuation rows hang under the text, nested lists indent.
func (r *mdRender) list(l *ast.List, indent string, quoted int) {
	num := l.Start
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		mark := "• "
		if l.IsOrdered() {
			mark = strconv.Itoa(num) + ". "
			num++
		}
		first := indent + mark
		cont := indent + strings.Repeat(" ", runewidth.StringWidth(mark))
		for c := it.FirstChild(); c != nil; c = c.NextSibling() {
			switch t := c.(type) {
			case *ast.List:
				if first != "" {
					r.raw(strings.TrimRight(first, " "), quoted)
					first = ""
				}
				r.list(t, cont, quoted)
			case *ast.Paragraph, *ast.TextBlock:
				r.para(c, first, cont, quoted, 0)
				first = ""
			case *ast.FencedCodeBlock, *ast.CodeBlock:
				if first != "" {
					r.raw(strings.TrimRight(first, " "), quoted)
					first = ""
				}
				r.code(c, cont, quoted)
			default:
				r.blocks(c, cont, quoted)
			}
		}
		if first != "" {
			r.raw(strings.TrimRight(first, " "), quoted)
		}
	}
}

// code keeps a code block's rows unwrapped, indented under its context.
func (r *mdRender) code(n ast.Node, indent string, quoted int) {
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		s := strings.TrimRight(string(seg.Value(r.src)), "\r\n")
		r.raw(indent+"    "+s, quoted)
	}
}

// para renders one paragraph: first prefixes its first row, cont the rest.
func (r *mdRender) para(n ast.Node, first, cont string, quoted int, attrs core.LineAttrs) {
	var toks []mdTok
	r.inline(n, attrs, &toks)
	r.wrap(toks, first, cont, quoted)
}

// inline flattens n's inline children into tokens, markup removed.
func (r *mdRender) inline(n ast.Node, attrs core.LineAttrs, toks *[]mdTok) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Text:
			seg := t.Segment
			*toks = append(*toks, mdTok{text: string(seg.Value(r.src)), attrs: attrs})
			if t.HardLineBreak() {
				*toks = append(*toks, mdTok{brk: 2})
			} else if t.SoftLineBreak() {
				*toks = append(*toks, mdTok{brk: 1})
			}
		case *ast.String:
			*toks = append(*toks, mdTok{text: string(t.Value), attrs: attrs})
		case *ast.Emphasis:
			a := attrs | core.AttrItalic
			if t.Level >= 2 {
				a = attrs | core.AttrBold
			}
			r.inline(c, a, toks)
		case *ast.CodeSpan:
			r.inline(c, attrs, toks)
		case *ast.Link:
			r.inline(c, attrs|core.AttrUnderline, toks)
			*toks = append(*toks, mdTok{text: " (" + string(t.Destination) + ")", attrs: attrs})
		case *ast.AutoLink:
			*toks = append(*toks, mdTok{text: string(t.URL(r.src)), attrs: attrs | core.AttrUnderline})
		case *ast.RawHTML:
			for i := 0; i < t.Segments.Len(); i++ {
				seg := t.Segments.At(i)
				*toks = append(*toks, mdTok{text: string(seg.Value(r.src)), attrs: attrs})
			}
		default:
			r.inline(c, attrs, toks)
		}
	}
}

// wrapWidth is the row width the document wraps to.
func (r *mdRender) wrapWidth() int {
	if r.width <= 0 {
		return mdUnbounded
	}
	return r.width
}

// wrap lays the tokens into rows. Words break at spaces; a word wider
// than a row hard-breaks on a rune boundary. A hard break ends its row.
func (r *mdRender) wrap(toks []mdTok, first, cont string, quoted int) {
	var (
		buf      []srune // the open row's content
		bufW     int
		word     []srune // the word being collected
		wordW    int
		space    bool // a breakable space sits before the next word
		prefix   = first
		avail    = func() int { return r.wrapWidth() - runewidth.StringWidth(prefix) }
		flushRow = func() {
			r.emit(prefix, buf, quoted)
			buf, bufW = nil, 0
			prefix = cont
		}
		place = func() {
			if len(word) == 0 {
				return
			}
			sep := 0
			if bufW > 0 && space {
				sep = 1
			}
			if bufW > 0 && bufW+sep+wordW > avail() {
				flushRow()
				sep = 0
			}
			if wordW > avail() {
				// an overlong word breaks on rune boundaries, row by row
				for _, sr := range word {
					rw := runewidth.RuneWidth(sr.r)
					if bufW > 0 && bufW+rw > avail() {
						flushRow()
					}
					buf = append(buf, sr)
					bufW += rw
				}
			} else {
				if sep == 1 {
					buf = append(buf, srune{r: ' '})
					bufW++
				}
				buf = append(buf, word...)
				bufW += wordW
			}
			word, wordW, space = nil, 0, false
		}
	)
	for _, t := range toks {
		switch t.brk {
		case 1:
			place()
			space = true
			continue
		case 2:
			place()
			if bufW > 0 {
				flushRow()
			}
			space = false
			continue
		}
		for _, c := range t.text {
			if c == ' ' || c == '\t' || c == '\n' {
				place()
				space = true
				continue
			}
			word = append(word, srune{r: c, a: t.attrs})
			wordW += runewidth.RuneWidth(c)
		}
	}
	place()
	if bufW > 0 {
		flushRow()
	}
}

// emit appends one row: the prefix, then the content as runs split where
// the emphasis changes.
func (r *mdRender) emit(prefix string, buf []srune, quoted int) {
	var runs []core.Run
	var b strings.Builder
	b.WriteString(prefix)
	if prefix != "" {
		runs = append(runs, core.Run{Text: prefix})
	}
	start := len(runs)
	for _, sr := range buf {
		b.WriteRune(sr.r)
		if n := len(runs); n > start && runs[n-1].Attrs == sr.a {
			runs[n-1].Text += string(sr.r)
			continue
		}
		runs = append(runs, core.Run{Text: string(sr.r), Attrs: sr.a})
	}
	r.lines = append(r.lines, core.Line{Text: b.String(), Kind: core.LineBody, Quoted: quoted, Runs: runs})
}

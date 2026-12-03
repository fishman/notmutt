// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Drop paste bounds: a drop is a handful of paths; anything larger is text,
// and the greedy rejoin below stays a few thousand stats at most.
const (
	maxDropBytes  = 64 << 10
	maxDropTokens = 64
)

// IsFile reports whether p names an existing regular file.
func IsFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// IsAttachable reports whether p names an existing regular file or a
// directory (a directory attaches as a zip).
func IsAttachable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && (fi.IsDir() || fi.Mode().IsRegular())
}

// dropToken is one lexed word of a pasted line: quoted words are whole
// paths, unquoted ones may rejoin across their whitespace gap.
type dropToken struct {
	text, gap string
	quoted    bool
}

// DroppedPaths parses what a terminal pastes for dropped files (foot
// quotes on the normal screen and not on the alternate one, Ghostty
// backslash-escapes, file:// URIs). ok only when the whole paste resolves
// to existing files; anything else is text. Never a shell.
func DroppedPaths(text string, isFile func(string) bool) (paths []string, ok bool) {
	if len(text) > maxDropBytes {
		return nil, false
	}
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		toks, ok := lexDropLine(line)
		if n += len(toks); !ok || n > maxDropTokens {
			return nil, false
		}
		for i := 0; i < len(toks); {
			j, p := matchDrop(toks, i, isFile)
			if j == i {
				return nil, false
			}
			paths, i = append(paths, p), j
		}
	}
	return paths, len(paths) > 0
}

// matchDrop resolves the path starting at toks[i]: a quoted token alone,
// else the longest run of unquoted tokens rejoined with their gaps (foot's
// alternate screen leaves spaces in names unescaped). Returns the next
// index, i when nothing resolves.
func matchDrop(toks []dropToken, i int, isFile func(string) bool) (int, string) {
	if toks[i].quoted {
		if p, ok := dropPath(toks[i].text); ok && isFile(p) {
			return i + 1, p
		}
		return i, ""
	}
	end := i + 1
	for end < len(toks) && !toks[end].quoted {
		end++
	}
	for j := end; j > i; j-- {
		var b strings.Builder
		b.WriteString(toks[i].text)
		for _, t := range toks[i+1 : j] {
			b.WriteString(t.gap + t.text)
		}
		if p, ok := dropPath(b.String()); ok && isFile(p) {
			return j, p
		}
	}
	return i, ""
}

// dropPath turns a token into an absolute local path: file:// URIs on
// this host decode, ~ expands, relative paths are text.
func dropPath(s string) (string, bool) {
	if strings.HasPrefix(s, "file://") {
		u, err := url.Parse(s)
		if err != nil || (u.Host != "" && u.Host != "localhost") {
			return "", false
		}
		s = u.Path
	}
	s = ExpandHome(s)
	return s, filepath.IsAbs(s)
}

// lexDropLine splits a line on whitespace, honoring '...' and "..."
// quoting and backslash escapes (\' inside single quotes too, as foot
// writes it). ok false on an unterminated quote.
func lexDropLine(line string) (toks []dropToken, ok bool) {
	var cur strings.Builder
	gap, in, quoted, have := "", rune(0), false, false
	flush := func() {
		if have {
			toks = append(toks, dropToken{text: cur.String(), gap: gap, quoted: quoted})
		}
		cur.Reset()
		gap, quoted, have = "", false, false
	}
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\\' && i+1 < len(rs):
			i++
			cur.WriteRune(rs[i])
			have = true
		case in != 0 && r == in:
			in = 0
		case in != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			in, quoted, have = r, true, true
		case r == ' ' || r == '\t':
			if have {
				flush()
			}
			gap += string(r)
		default:
			cur.WriteRune(r)
			have = true
		}
	}
	flush()
	return toks, in == 0
}

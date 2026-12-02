// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"slices"
	"testing"
)

// TestDroppedPaths pins the drop formats terminals paste for files: foot
// quotes on the normal screen and not on the alternate one (spaces in
// names unescaped, ' as \'), Ghostty backslash-escapes, file:// URIs.
// Only a paste that resolves entirely to existing files is a drop.
func TestDroppedPaths(t *testing.T) {
	files := map[string]bool{
		"/tmp/a b.pdf": true, "/tmp/c.png": true, "/tmp/it's.pdf": true,
		"/tmp/a": true, "/home/alpha/doc.txt": true,
	}
	isFile := func(p string) bool { return files[p] }
	t.Setenv("HOME", "/home/alpha")
	cases := []struct {
		name, in string
		want     []string
	}{
		{"foot quoted", `'/tmp/a b.pdf' '/tmp/c.png'`, []string{"/tmp/a b.pdf", "/tmp/c.png"}},
		{"foot alt screen unquoted", `/tmp/a b.pdf /tmp/c.png`, []string{"/tmp/a b.pdf", "/tmp/c.png"}},
		{"foot quoted apostrophe", `'/tmp/it\'s.pdf'`, []string{"/tmp/it's.pdf"}},
		{"foot unquoted apostrophe", `/tmp/it\'s.pdf`, []string{"/tmp/it's.pdf"}},
		{"longest match wins", `/tmp/a b.pdf`, []string{"/tmp/a b.pdf"}},
		{"backslash escaped", `/tmp/a\ b.pdf /tmp/c.png `, []string{"/tmp/a b.pdf", "/tmp/c.png"}},
		{"double quoted", `"/tmp/a b.pdf"`, []string{"/tmp/a b.pdf"}},
		{"file uri", "file:///tmp/a%20b.pdf file://localhost/tmp/c.png", []string{"/tmp/a b.pdf", "/tmp/c.png"}},
		{"one per line", "/tmp/c.png\r\n/tmp/a b.pdf\n", []string{"/tmp/c.png", "/tmp/a b.pdf"}},
		{"home", "~/doc.txt", []string{"/home/alpha/doc.txt"}},
		{"plain text", "hello world", nil},
		{"path plus text", "/tmp/c.png and more", nil},
		{"missing file", "/tmp/nope.png", nil},
		{"relative path", "c.png", nil},
		{"remote file uri", "file://otherhost/tmp/c.png", nil},
		{"web uri", "https://example.com/c.png", nil},
		{"unterminated quote", `'/tmp/c.png`, nil},
		{"empty", "  \n ", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DroppedPaths(tc.in, isFile)
			if ok != (tc.want != nil) || !slices.Equal(got, tc.want) {
				t.Fatalf("DroppedPaths(%q) = %q, %v; want %q", tc.in, got, ok, tc.want)
			}
		})
	}
}

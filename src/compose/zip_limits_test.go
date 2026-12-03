// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"fmt"
	"path/filepath"
	"testing"

	"notmutt/lib/testutil"
)

func TestCheckFolderLimits(t *testing.T) {
	defer SetFolderLimits(FolderLimits{MaxFiles: 10, MaxDepth: 1})
	cases := []struct {
		name    string
		limits  FolderLimits
		files   int
		sub     string // subfolder path that holds one extra level
		over    bool
		wantN   int // files reported, checked when > 0
		wantLvl int // depth reported, checked when > 0
	}{
		{"10 flat files at the limit", FolderLimits{10, 1}, 10, "", false, 0, 0},
		{"11 flat files prompt", FolderLimits{10, 1}, 11, "", true, 11, 0},
		{"one subfolder level", FolderLimits{10, 1}, 2, "sub", false, 0, 1},
		{"two subfolder levels prompt", FolderLimits{10, 1}, 2, filepath.Join("sub", "deeper"), true, 0, 2},
		{"zero limits never prompt", FolderLimits{0, 0}, 30, filepath.Join("a", "b", "c"), false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			SetFolderLimits(tc.limits)
			d := filepath.Join(t.TempDir(), "f")
			for i := range tc.files {
				testutil.WriteFile(t, filepath.Join(d, fmt.Sprintf("x%d", i)), "x")
			}
			if tc.sub != "" {
				testutil.WriteFile(t, filepath.Join(d, tc.sub, ".keep"), "")
			}
			files, depth, over := CheckFolder(d)
			if over != tc.over || (tc.wantN > 0 && files != tc.wantN) || (tc.wantLvl > 0 && depth != tc.wantLvl) {
				t.Fatalf("files=%d depth=%d over=%v", files, depth, over)
			}
		})
	}
}

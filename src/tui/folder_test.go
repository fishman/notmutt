// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v3"

	"notmutt/compose"
	"notmutt/lib/testutil"
)

// folderOf makes a folder of n files under a temp dir.
func folderOf(t *testing.T, n int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "photos")
	for i := range n {
		testutil.WriteFile(t, filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), "x")
	}
	return dir
}

// TestPasteFolder: a dropped folder within the limits zips straight away;
// past the file limit nothing zips until the prompt is answered - enter
// attaches one temp zip, esc attaches nothing.
func TestPasteFolder(t *testing.T) {
	compose.SetFolderLimits(compose.FolderLimits{MaxFiles: 10, MaxDepth: 1})
	for _, tc := range []struct {
		files int
		key   tcell.Key // the prompt answer; 0 = no prompt expected
		want  int
	}{{3, 0, 1}, {11, tcell.KeyEnter, 1}, {11, tcell.KeyEsc, 0}} {
		dir := folderOf(t, tc.files)
		m := openDialogue(t, model(), "t1")
		next, _ := m.Update(PasteMsg{Text: dir})
		m = next
		if tc.key != 0 {
			if c, ok := m.dialogue.(*confirmDialogue); !ok || c.folder != dir {
				t.Fatalf("an over-limit folder must ask first: %+v", m.dialogue)
			}
			if n := len(m.tabs[0].Attachments); n != 0 {
				t.Fatalf("nothing attaches before the answer: %d", n)
			}
			m = pressType(t, m, tc.key)
		}
		atts := m.tabs[0].Attachments
		if m.dialogue != nil || len(atts) != tc.want {
			t.Fatalf("%d files, key %v: dialogue %+v, attachments %+v", tc.files, tc.key, m.dialogue, atts)
		}
		if tc.want == 1 && (!atts[0].Temp || atts[0].Name != "photos.zip") {
			t.Fatalf("the folder must attach as a temp zip: %+v", atts[0])
		}
		compose.RemoveTemp(atts)
	}
}

// TestClosedTabRemovesZip: abort and save-as-draft both end the tab in
// closeTab, which deletes the tab's zipped folders.
func TestClosedTabRemovesZip(t *testing.T) {
	compose.SetFolderLimits(compose.FolderLimits{MaxFiles: 10, MaxDepth: 1})
	saved := onDraft
	defer func() { onDraft = saved }()
	onDraft = func(compose.State) error { return nil }
	for _, key := range []string{"y", "d"} { // y confirms abort, d saves the draft
		m := openDialogue(t, model(), "t1")
		next, _ := m.Update(PasteMsg{Text: folderOf(t, 2)})
		m = next
		zip := m.tabs[0].Attachments[0].Path
		m = press(t, m, "q")
		if _, ok := m.dialogue.(*confirmDialogue); !ok {
			t.Fatalf("q must ask to abort: %+v", m.dialogue)
		}
		if key == "y" {
			m = pressType(t, m, tcell.KeyEnter)
		} else {
			m = press(t, m, key)
		}
		if len(m.tabs) != 0 {
			t.Fatalf("%s must close the tab", key)
		}
		if _, err := os.Stat(zip); !os.IsNotExist(err) {
			t.Fatalf("%s: the zip must be removed: %v", key, err)
		}
		if _, err := os.Stat(filepath.Dir(zip)); !os.IsNotExist(err) {
			t.Fatalf("%s: the zip dir must be removed: %v", key, err)
		}
	}
}

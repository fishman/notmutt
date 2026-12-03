// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"os"
	"path/filepath"

	"notmutt/compose"
)

// folderConfirm is the zip prompt: a folder past the [attach-folder]
// limits asks before it is zipped (yes zips it, esc cancels). nil when
// the path needs no prompt.
func folderConfirm(path string) dialogue {
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return nil
	}
	files, depth, over := compose.CheckFolder(path)
	if !over {
		return nil
	}
	return &confirmDialogue{
		label:  fmt.Sprintf("zip %s? %d files, %d levels deep", filepath.Base(path), files, depth),
		folder: path,
	}
}

// attachPath attaches path to st, or returns the zip prompt for a folder
// past the limits: nothing attaches until the prompt is confirmed.
func attachPath(st *compose.State, path string) (dialogue, error) {
	if d := folderConfirm(path); d != nil {
		return d, nil
	}
	return nil, st.AddAttachment(path)
}

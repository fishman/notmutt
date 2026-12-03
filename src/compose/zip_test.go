// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"notmutt/lib/testutil"
)

// zippedTree attaches a two-level folder (report/a.txt, report/sub/b.txt)
// and returns the state and the folder.
func zippedTree(t *testing.T) (State, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "report")
	testutil.WriteFile(t, filepath.Join(dir, "a.txt"), "alpha")
	testutil.WriteFile(t, filepath.Join(dir, "sub", "b.txt"), "beta")
	var s State
	if err := s.AddAttachment(dir); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func zipEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string]string{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			out[f.Name] = ""
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

func TestAddAttachmentZipsFolder(t *testing.T) {
	s, dir := zippedTree(t)
	if len(s.Attachments) != 1 {
		t.Fatalf("attachments = %d, want 1", len(s.Attachments))
	}
	a := s.Attachments[0]
	if !a.Temp || a.Name != "report.zip" || a.MimeType != "application/zip" {
		t.Fatalf("attachment = %+v, want temp report.zip application/zip", a)
	}
	if filepath.Dir(a.Path) == filepath.Dir(dir) {
		t.Fatalf("zip %s must live in its own temp dir", a.Path)
	}
	got := zipEntries(t, a.Path)
	want := map[string]string{
		"report/sub/":      "",
		"report/a.txt":     "alpha",
		"report/sub/b.txt": "beta",
	}
	keys := func(m map[string]string) []string {
		var k []string
		for n := range m {
			k = append(k, n)
		}
		sort.Strings(k)
		return k
	}
	if len(got) != len(want) {
		t.Fatalf("zip entries = %v, want %v", keys(got), keys(want))
	}
	for n, c := range want {
		if got[n] != c {
			t.Fatalf("entry %q = %q, want %q", n, got[n], c)
		}
	}
}

func TestRemoveTempDeletesZipAndKeepsOriginal(t *testing.T) {
	s, dir := zippedTree(t)
	zp := s.Attachments[0].Path
	RemoveTemp(s.Attachments)
	if _, err := os.Stat(zp); !os.IsNotExist(err) {
		t.Fatalf("zip still present after RemoveTemp: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(zp)); !os.IsNotExist(err) {
		t.Fatalf("zip dir still present after RemoveTemp: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("original folder must survive: %v", err)
	}
}

func TestRemoveTempIgnoresOwnedFalse(t *testing.T) {
	f := testutil.WriteFile(t, filepath.Join(t.TempDir(), "keep.txt"), "x")
	RemoveTemp([]Attachment{{Path: f}})
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("non-temp attachment removed: %v", err)
	}
}

func TestSpoolTempCopiesZipsIntoSpool(t *testing.T) {
	s, _ := zippedTree(t)
	plain := testutil.WriteFile(t, filepath.Join(t.TempDir(), "plain.pdf"), "pdf")
	if err := s.AddAttachment(plain); err != nil {
		t.Fatal(err)
	}
	spool := t.TempDir()
	out, originals, err := SpoolTemp(spool, "42", s.Attachments)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || len(originals) != 1 {
		t.Fatalf("out=%d originals=%d, want 2 and 1", len(out), len(originals))
	}
	if out[0].Path == s.Attachments[0].Path || filepath.Dir(out[0].Path) != spool || !out[0].Temp {
		t.Fatalf("zip not spooled: %+v", out[0])
	}
	if out[1].Path != plain || out[1].Temp {
		t.Fatalf("plain attachment must pass through: %+v", out[1])
	}
	if got := zipEntries(t, out[0].Path); got["report/a.txt"] != "alpha" {
		t.Fatalf("spool copy lost content: %v", got)
	}
	// the original is still there until the caller removes it
	if _, err := os.Stat(originals[0].Path); err != nil {
		t.Fatalf("original removed too early: %v", err)
	}
	RemoveTemp(originals)
	if _, err := os.Stat(out[0].Path); err != nil {
		t.Fatalf("spool copy removed with the original: %v", err)
	}
	info, _ := os.Stat(out[0].Path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("spool copy mode = %o, want 600", info.Mode().Perm())
	}
}

func TestMissingAndExisting(t *testing.T) {
	ok := testutil.WriteFile(t, filepath.Join(t.TempDir(), "here.txt"), "x")
	atts := []Attachment{{Name: "here.txt", Path: ok}, {Name: "gone.txt", Path: filepath.Join(t.TempDir(), "gone.txt")}}
	if m := MissingAttachments(atts); len(m) != 1 || m[0] != "gone.txt" {
		t.Fatalf("missing = %v, want [gone.txt]", m)
	}
	if e := Existing(atts); len(e) != 1 || e[0].Name != "here.txt" {
		t.Fatalf("existing = %+v, want [here.txt]", e)
	}
}

func TestDroppedFolderAttaches(t *testing.T) {
	_, dir := zippedTree(t)
	paths, ok := DroppedPaths("'"+dir+"'", IsAttachable)
	if !ok || len(paths) != 1 || paths[0] != dir {
		t.Fatalf("paths = %v ok=%v, want the folder", paths, ok)
	}
	if _, ok := DroppedPaths("'"+dir+"'", IsFile); ok {
		t.Fatal("IsFile must still refuse a folder")
	}
}

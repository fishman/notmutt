// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package compose

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// tempZipPrefix names the per-zip temp directory; RemoveTemp only
// removes directories it can recognise as its own.
const tempZipPrefix = "notmutt-zip-"

// FolderLimits: a folder over these asks before it is zipped. 0 turns
// that check off.
type FolderLimits struct {
	MaxFiles int // regular files in the whole tree
	MaxDepth int // subfolder levels below the folder (direct children = 1)
}

var folderLimits = FolderLimits{MaxFiles: 10, MaxDepth: 1}

// SetFolderLimits sets the zip prompt thresholds ([attach-folder]).
func SetFolderLimits(l FolderLimits) { folderLimits = l }

// CheckFolder reports the file count and subfolder depth under dir and
// whether that is over the limits. An unwalkable folder reports not over:
// ZipDir surfaces the error.
func CheckFolder(dir string) (files, depth int, over bool) {
	files, depth, _, err := walkFolder(dir)
	if err != nil {
		return 0, 0, false
	}
	l := folderLimits
	over = (l.MaxFiles > 0 && files > l.MaxFiles) || (l.MaxDepth > 0 && depth > l.MaxDepth)
	return files, depth, over
}

// walkFolder counts the regular files under dir, their total size, and
// the deepest subfolder level (direct subfolders are level 1).
func walkFolder(dir string) (files, depth int, size int64, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir() && p != dir:
			rel, _ := filepath.Rel(dir, p)
			depth = max(depth, strings.Count(rel, string(filepath.Separator))+1)
		case d.Type().IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			files++
			size += fi.Size()
		}
		return nil
	})
	return files, depth, size, err
}

// maxFolderBytes caps the uncompressed size of an attached folder: a
// paste of a large tree must not fill the temp dir.
const maxFolderBytes = 256 << 20

// ZipDir packs dir into a fresh temp zip and returns its path. Each zip
// gets its own directory so cleanup removes exactly what was made.
// Symlinks and special files are skipped.
func ZipDir(dir string) (string, error) {
	_, _, total, err := walkFolder(dir)
	if err != nil {
		return "", err
	}
	if total > maxFolderBytes {
		return "", fmt.Errorf("%s: %d MB is over the %d MB folder limit", dir, total>>20, maxFolderBytes>>20)
	}
	tmp, err := os.MkdirTemp("", tempZipPrefix)
	if err != nil {
		return "", err
	}
	base := filepath.Base(filepath.Clean(dir))
	out := filepath.Join(tmp, base+".zip")
	if err := writeZip(out, dir, base); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return out, nil
}

func writeZip(out, dir, base string) (err error) {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	zw := zip.NewWriter(f)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(filepath.Join(base, rel))
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			_, err := zw.Create(name + "/")
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return addFile(zw, p, d, name)
	})
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	return err
}

func addFile(zw *zip.Writer, p string, d fs.DirEntry, name string) error {
	fi, err := d.Info()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name = name
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	src, err := os.Open(p)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.Copy(w, src)
	return err
}

// RemoveTemp deletes the files behind temp attachments (zipped folders
// and their spool copies) and the zip directory they were made in. Only
// attachments marked Temp are touched; the originals never are.
func RemoveTemp(atts []Attachment) {
	for _, a := range atts {
		if !a.Temp {
			continue
		}
		os.Remove(a.Path)
		if dir := filepath.Dir(a.Path); strings.HasPrefix(filepath.Base(dir), tempZipPrefix) {
			os.Remove(dir)
		}
	}
}

// MissingAttachments returns the names of attachments whose files no
// longer exist.
func MissingAttachments(atts []Attachment) []string {
	var out []string
	for _, a := range atts {
		if !exists(a.Path) {
			out = append(out, a.Name)
		}
	}
	return out
}

// Existing returns the attachments whose files still exist, in order.
func Existing(atts []Attachment) []Attachment {
	out := make([]Attachment, 0, len(atts))
	for _, a := range atts {
		if exists(a.Path) {
			out = append(out, a)
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// SpoolTemp moves the temp attachments (zipped folders) into dir, the
// persistent schedule spool, so a scheduled mail survives a reboot:
// the temp dir does not. Each copy is named by id and position, 0600,
// and marked Temp so delivery removes it. The originals are returned
// for removal once the spool record is durable; on error nothing is
// left behind.
func SpoolTemp(dir, id string, atts []Attachment) (out []Attachment, originals []Attachment, err error) {
	out = make([]Attachment, 0, len(atts))
	var made []string
	fail := func(err error) ([]Attachment, []Attachment, error) {
		for _, p := range made {
			os.Remove(p)
		}
		return nil, nil, err
	}
	for i, a := range atts {
		if !a.Temp {
			out = append(out, a)
			continue
		}
		dst := filepath.Join(dir, fmt.Sprintf("%s-%d-%s", id, i, a.Name))
		if err := copyNew(a.Path, dst); err != nil {
			return fail(err)
		}
		made = append(made, dst)
		originals = append(originals, a)
		a.Path = dst
		out = append(out, a)
	}
	return out, originals, nil
}

// copyNew copies src to a new 0600 file at dst (O_EXCL: never clobbers).
func copyNew(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

// Package compose is the send/reply dialogue state machine (R4): pure
// Go, no UI code, no notmuch handle (R5). The state survives pauses
// (tab parking, editor runs) because it lives here, not in a widget.
package compose

import (
	"os"
	"path/filepath"
)

// Mode is the dialogue kind.
type Mode int

const (
	ModeCompose Mode = iota
	ModeReply
	ModeReplyAll
	ModeForward
)

// modeNames is the canonical Mode wire-name table: the event round
// trip parses (ParseMode) and renders (Mode.String) from one table.
var modeNames = map[Mode]string{
	ModeCompose:  "compose",
	ModeReply:    "reply",
	ModeReplyAll: "reply-all",
	ModeForward:  "forward",
}

func (m Mode) String() string {
	if s, ok := modeNames[m]; ok {
		return s
	}
	return "compose"
}

// Phase is the dialogue state machine (spec section 5): editing ->
// (y) sending -> sent (tab closes) | failed (Output kept, e retries);
// q arms aborting, a second q confirms.
type Phase int

const (
	PhaseEditing Phase = iota
	PhaseAborting
	PhaseSending
	PhaseFailed
)

// Attachment is one composed attachment: the file path, its base name
// on the wire, its size, and the MIME type its Content-Type will carry
// (MimeTypeOf at attach time, octet-stream when the extension is unknown).
type Attachment struct {
	Name, Path string
	Size       int64
	MimeType   string
	// DraftPart selects the byte source: 0 = Path is the plain file to
	// attach (a fresh compose, a forwarded original); > 0 = Path is a
	// message file and the bytes are its (DraftPart-1)-th attachment
	// part, streamed at assembly (a resumed draft, a carried forward).
	DraftPart int
	// Temp marks a file the client owns (a zipped folder, or its spool
	// copy): removed after the send or the scheduled delivery.
	Temp bool
}

// Security is the dialogue's crypto flag set (R10): none, sign,
// encrypt, sign+encrypt. A dialogue flag only - the transport ignores
// it (no crypto engine yet) - but it renders and survives the round trip.
type Security int

const (
	SecurityNone Security = iota
	SecuritySign
	SecurityEncrypt
	SecuritySignEncrypt
)

// securityNames is the canonical Security wire-name table: the round
// trip parses (parseSecurity) and renders (Security.String) from one table.
var securityNames = map[Security]string{
	SecurityNone:        "none",
	SecuritySign:        "sign",
	SecurityEncrypt:     "encrypt",
	SecuritySignEncrypt: "sign+encrypt",
}

func (s Security) String() string {
	if n, ok := securityNames[s]; ok {
		return n
	}
	return "none"
}

func (s Security) Next() Security {
	return Security((s + 1) % (SecuritySignEncrypt + 1))
}

// Signing and Encrypting decode the dialogue's one security selection. Every
// send and picker path uses these methods rather than repeating the state set.
func (s Security) Signing() bool {
	return s == SecuritySign || s == SecuritySignEncrypt
}

func (s Security) Encrypting() bool {
	return s == SecurityEncrypt || s == SecuritySignEncrypt
}

// State is one dialogue (R4): fields, attachments, send progress,
// error output. The signature is stored SEPARATELY from the body
// (SignatureBody) - re-attached at buffer build and assembly. A
// parsed-back buffer whose tail no longer matches detaches the
// signature (the tail is the user's text now), so Body never carries
// an attached block - the spec's exact-tail replace is structural.
type State struct {
	ID            string
	Mode          Mode
	Account       string
	From          string
	To, Cc        []string
	Bcc, ReplyTo  []string
	Subject       string
	Body          string
	Attachments   []Attachment
	Signature     string // signature name ("" = none)
	SignatureBody string
	Fcc           string // sent-folder path, derived from the account
	Markdown      bool
	Security      Security
	MessageID     string // original message-id (In-Reply-To)
	References    []string
	OriginalID    string // original notmuch id (reply/forward tagging)
	// PGPKey is the selected gpg secret-key fingerprint for signing.
	// Empty lets gpg resolve the sender's default signing key.
	PGPKey string
	// ResumePath is the stored draft file this dialogue edits (the
	// resume-draft key): a successful send retires it, an abort-to-save
	// replaces it. Empty for every fresh compose (reply/forward/AI/CRM).
	ResumePath string
	Phase      Phase
	Output     string // send job captured output (failed)
	BodyPath   string // editor buffer file backing the body (mutt's msgbody): TUI-owned, created at open, reused by e, removed on close
}

// NewCompose opens a blank compose dialogue.
func NewCompose(account, from, sigName, sigBody string) *State {
	return &State{
		Mode: ModeCompose, Account: account, From: from,
		Signature: sigName, SignatureBody: sigBody,
	}
}

// SetSignature switches the signature (the fuzzy picker): body
// untouched - a field swap of the stored block.
func (s *State) SetSignature(name, body string) {
	s.Signature, s.SignatureBody = name, body
}

// AddAttachment stats a path and appends it. A directory attaches as a
// zip of its tree (a temp file, removed after send); missing paths
// error - the prompt stays open.
func (s *State) AddAttachment(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		zp, err := ZipDir(path)
		if err != nil {
			return err
		}
		zi, err := os.Stat(zp)
		if err != nil {
			RemoveTemp([]Attachment{{Path: zp, Temp: true}})
			return err
		}
		s.Attachments = append(s.Attachments, Attachment{Name: filepath.Base(path) + ".zip", Path: zp, Size: zi.Size(), MimeType: MimeTypeOf(zp), Temp: true})
		return nil
	}
	s.Attachments = append(s.Attachments, Attachment{Name: filepath.Base(path), Path: path, Size: fi.Size(), MimeType: MimeTypeOf(path)})
	return nil
}

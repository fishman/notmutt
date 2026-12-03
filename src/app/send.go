// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"notmutt/compose"
	"notmutt/config"
	"notmutt/core"
	"notmutt/filter"
	"notmutt/lib/crypto"
	"notmutt/notmuch"
)

// sendArgs builds the transport argv (the mutt sendmail contract): the
// configured args first, then the envelope recipients (To + Cc + Bcc)
// - the transport cannot deliver without them. The message flows on
// stdin; msmtp resolves the account from the From header. A fresh
// slice - the config's args never mutate.
func sendArgs(cfg config.Send, st compose.State) []string {
	args := make([]string, 0, len(cfg.Args)+len(st.To)+len(st.Cc)+len(st.Bcc))
	args = append(args, cfg.Args...)
	args = append(args, st.To...)
	args = append(args, st.Cc...)
	args = append(args, st.Bcc...)
	return args
}

// sendJob runs the send (spec section 8): assemble, apply the selected PGP
// transform, then delivery (deliverSend) and the dialogue's SendResult.
// Transport first: what was not delivered is not stored.
func sendJob(env applyEnv, view *core.View, st compose.State) {
	bus := env.bus
	var buf bytes.Buffer
	if err := st.Assemble(&buf); err != nil {
		bus.Publish(core.SendResult{TabID: st.ID, OK: false, Err: err})
		return
	}
	data := buf.Bytes()
	if st.Security != compose.SecurityNone {
		sign, encrypt := st.Security.Signing(), st.Security.Encrypting()
		var err error
		data, err = crypto.TransformPGP(crypto.NewPGP(env.cfg.Crypto.GPGCommand), data, sign, encrypt, st.PGPKey, pgpRecipients(st, sign && encrypt))
		if err != nil {
			bus.Publish(core.SendResult{TabID: st.ID, OK: false, Err: err})
			return
		}
	}
	note, out, err := deliverSend(env, st, data)
	if err != nil {
		bus.Publish(core.SendResult{TabID: st.ID, OK: false, Output: out, Err: err})
		return
	}
	compose.RemoveTemp(st.Attachments)
	bus.Publish(core.SendResult{TabID: st.ID, OK: true, Output: note})
	bus.Publish(core.ViewDiff{View: view.ViewName()})
}

func pgpRecipients(st compose.State, includeSender bool) []string {
	seen := make(map[string]bool, len(st.To)+len(st.Cc)+len(st.Bcc)+1)
	out := make([]string, 0, len(seen))
	add := func(values []string) {
		for _, v := range values {
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	add(st.To)
	add(st.Cc)
	add(st.Bcc)
	if includeSender {
		add([]string{st.From})
	}
	return out
}

// deliverSend runs the delivery core for pre-assembled bytes: the
// transport argv exec with the message on stdin and output captured
// (F4 - no shell, no interpolation), then fcc + reindex + reply tag.
// Transport first: what was not delivered is not stored. A delivered
// message never fails on a fcc error (a retry would double-send) - the
// note carries it. A missing mail root leaves the fcc empty and skips
// it silently. Shared by the dialogue send and the scheduled mailer.
func deliverSend(env applyEnv, st compose.State, data []byte) (note, out string, err error) {
	worker, cfg, root := env.worker, env.cfg, env.root
	cmd := exec.Command(cfg.Send.Command, sendArgs(cfg.Send, st)...)
	cmd.Stdin = bytes.NewReader(compose.DropBcc(data))
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return "", string(raw), fmt.Errorf("send: %w: %s", err, strings.TrimSpace(string(raw)))
	}
	sent := st.Fcc
	if sent == "" {
		sent = sentPath(root, st.Account, cfg.Accounts[st.Account])
	}
	if a := cfg.Accounts[st.Account]; sent != "" && !a.NoFcc && !a.ReadOnly {
		if err := writeFcc(compose.ExpandHome(sent), data); err != nil {
			note = "fcc failed: " + err.Error()
		}
	}
	// the sent copy is in the maildir now: index and classify it so the
	// folder rule tags it sent (R2)
	indexWrite(worker, cfg, root)
	if st.OriginalID != "" {
		tag := "replied"
		if st.Mode == compose.ModeForward {
			tag = "forwarded"
		}
		// the same seam the open read-mark uses: the flag write renames
		// the original's file, so holding rows must follow. A delivered
		// message never fails on this - the note carries it.
		if err := env.tagWrite(st.OriginalID, []notmuch.TagOp{{Tag: tag, Add: true}}, false); err != nil {
			note = appendNote(note, "reply tag failed: "+err.Error())
		}
	}
	// a successful send retires the resumed draft (spec: edit-and-send
	// removes it). Retirement is success-only; a retire failure notes the
	// delivered send, never fails it (a retry would double-send).
	if st.ResumePath != "" {
		if err := retireDraftPath(worker, st.ResumePath); err != nil {
			note = appendNote(note, "draft retire failed: "+err.Error())
		}
	}
	return note, "", nil
}

// appendNote stacks a post-delivery failure onto the note; the notes
// never fail a delivered send (a retry would double-send).
func appendNote(note, add string) string {
	if note == "" {
		return add
	}
	return note + "; " + add
}

// writeFcc lands the sent/draft copy in the maildir new/ slot (maildir
// convention: delivery lands in new, the sync tool flags into cur).
// Unique name, 0600 (F5) - seconds since the epoch, pid, hostname, so
// the client's files carry the same shape as the sync tool's own.
func writeFcc(dir string, data []byte) error {
	sub := filepath.Join(dir, "new")
	if err := os.MkdirAll(sub, 0700); err != nil {
		return err
	}
	host, _ := os.Hostname()
	name := filepath.Join(sub, fmt.Sprintf("%d.%d.%s", time.Now().Unix(), os.Getpid(), host))
	return os.WriteFile(name, data, 0600)
}

// indexWrite indexes a client-written copy (a draft save, a sent fcc)
// and classifies the bracket that new produced. The poll would never
// classify it: the copy is already indexed by this out-of-band new, so
// a later poll's own new finds nothing and the folder rule never fires
// - a fresh draft keeps notmuch's [new] inbox tag and never gains the
// draft tag. A disabled filter degrades to the bare index; a failed run
// warns and never fails the write (the copy is on disk either way).
func indexWrite(worker workerAPI, cfg config.Config, root string) {
	if !cfg.Filter.Enabled {
		worker.Call(notmuch.Action{Kind: notmuch.ActNew})
		return
	}
	if _, _, _, err := pollDiff(worker, cfg, root, pollSpec{}, nil); err != nil {
		diag.Warn("reindex", "err", err.Error())
	}
}

// sentPath derives the account's sent folder: the notmuch mail root
// plus the account's folder space plus the sent folder candidates,
// resolved through the mover's own machinery (first existing wins,
// else the first candidate - the sync tool creates the folder). A
// hard tag never needs a config option; an empty root leaves the fcc
// empty.
func sentPath(root, name string, a config.Account) string {
	if root == "" {
		return ""
	}
	cs := filter.Candidates(a, "sent")
	if len(cs) == 0 {
		cs = []string{"Sent"}
	}
	return filepath.Join(root, filter.ResolveFolder(root, a.Tag(name), cs))
}

// saveDraft writes the composition into the account's draft folder
// (the muttrc $postponed path as data, the same writeFcc shape -
// notmuch new picks it up with the draft folder rule). Local write,
// no transport; the error keeps the composition open. A missing mail
// root is an error - dropping the buffer silently loses the mail.
func saveDraft(bus *core.Bus, worker workerAPI, view *core.View, cfg config.Config, root string, st compose.State) error {
	var buf bytes.Buffer
	if err := st.Assemble(&buf); err != nil {
		return err
	}
	dir := draftPath(root, st.Account, cfg.Accounts[st.Account])
	if dir == "" {
		return fmt.Errorf("no mail root - the draft folder is unresolvable")
	}
	if err := writeFcc(dir, buf.Bytes()); err != nil {
		return err
	}
	indexWrite(worker, cfg, root)
	// an abort-to-save on a resumed draft replaces it: the new draft is
	// written and indexed, the previous one retires so exactly one stays
	if st.ResumePath != "" {
		if err := retireDraftPath(worker, st.ResumePath); err != nil {
			// the orphan logs, never fails the save - the dialogue is
			// closing either way
			diag.Warn("draft retire", "err", err.Error())
		}
	}
	bus.Publish(core.ViewDiff{View: view.ViewName()})
	return nil
}

// retireDraftPath drops a draft: the index link first (the mover's
// primitive), then the file. A file already gone is fine. A backend
// without path ops (the cli) no-ops the index silently - its `notmuch
// new` reconciles the removal next poll.
func retireDraftPath(worker workerAPI, p string) error {
	if p == "" {
		return nil
	}
	rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActRemovePaths, Paths: []string{p}})
	if err != nil || rpl.Err != nil {
		if !errors.Is(err, notmuch.ErrUnsupported) && !errors.Is(rpl.Err, notmuch.ErrUnsupported) {
			return fmt.Errorf("remove %s: %v %v", p, err, rpl.Err)
		}
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// draftPath derives the account's draft folder like sentPath ("draft"
// candidates from the preset/account data, the muttrc $postponed
// reference).
func draftPath(root, name string, a config.Account) string {
	if root == "" {
		return ""
	}
	cs := filter.Candidates(a, "draft")
	if len(cs) == 0 {
		cs = []string{"Drafts"}
	}
	return filepath.Join(root, filter.ResolveFolder(root, a.Tag(name), cs))
}

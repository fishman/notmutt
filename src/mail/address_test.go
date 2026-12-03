// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package mail

import (
	netmail "net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"notmutt/core"
)

// TestHeaderAddressesKeepNames: the header block and the parsed fields
// (the reply prefill's source) keep the display name; a name that needs
// quoting round-trips through an address parse, as compose assembly does.
func TestHeaderAddressesKeepNames(t *testing.T) {
	msg := "From: Alice <alice@example.com>\n" +
		"To: \"Doe, John\" <john@example.com>, carol@example.org, =?utf-8?q?Zo=C3=AB?= <zoe@example.net>\n" +
		"Subject: hello\nDate: Tue, 01 Jan 2019 00:00:00 +0000\n\nbody\n"
	p := filepath.Join(t.TempDir(), "msg")
	if err := os.WriteFile(p, []byte(msg), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := ParseMessage(p)
	if err != nil {
		t.Fatal(err)
	}
	wantTo := []string{`"Doe, John" <john@example.com>`, "carol@example.org", "Zoë <zoe@example.net>"}
	if m.From != "Alice <alice@example.com>" || strings.Join(m.To, "|") != strings.Join(wantTo, "|") {
		t.Fatalf("From = %q, To = %q", m.From, m.To)
	}
	for _, a := range m.To {
		if _, err := netmail.ParseAddress(a); err != nil {
			t.Fatalf("%q must parse back: %v", a, err)
		}
	}
	lines, _, _, err := RenderThread([]core.Message{{ID: "m1", ThreadID: "t1", Paths: []string{p}}}, core.RenderPlain, false, 0, false, false, "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := joinText(lines)
	if !strings.Contains(text, "From:    Alice <alice@example.com>") || !strings.Contains(text, "To:      "+strings.Join(wantTo, ", ")) {
		t.Fatalf("header block lost the names:\n%s", text)
	}
}

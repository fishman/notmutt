// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package mail

import (
	netmail "net/mail"
	"strings"

	"github.com/emersion/go-message/mail"
)

// addressList returns the named header's addresses as "Name <addr>"
// (bare addr when unnamed); nil when absent or unparsable.
func addressList(hdr mail.Header, name string) []string {
	addrs, err := hdr.AddressList(name)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, displayAddress(a))
	}
	return out
}

// displayAddress keeps the name readable (no encoded words) while staying
// parseable by compose assembly: a name with RFC 5322 specials is quoted.
func displayAddress(a *mail.Address) string {
	if a.Name == "" {
		return a.Address
	}
	name := a.Name
	if strings.ContainsAny(name, `"(),.:;<>@[\]`) {
		name = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
	}
	return name + " <" + a.Address + ">"
}

// AddrSpec is the bare address of "Name <addr>"; an unparsable value
// comes back trimmed.
func AddrSpec(s string) string {
	if a, err := netmail.ParseAddress(s); err == nil {
		return a.Address
	}
	return strings.TrimSpace(s)
}

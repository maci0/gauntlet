// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

// Display runs last in redactControlText and strips the control byte
// inside a credential name or address, joining "tok<US>en=..." to
// "token=..." (and "0@<DC2>0" to "0@0") only after every redaction pass
// ran, so the journaled control change carried the secret whole.
func TestRedactControlTextRedactsJoinedText(t *testing.T) {
	for _, in := range []string{
		"tok\x1fen=abcdefghijklmnop",
		"alice@\x120example.com",
	} {
		once := redactControlText(in)
		if strings.Contains(once, "abcdefghijklmnop") || strings.Contains(once, "@") {
			t.Errorf("redactControlText(%q) = %q: joined credential or address survived", in, once)
		}
		if twice := redactControlText(once); twice != once {
			t.Errorf("redactControlText not idempotent on %q: %q then %q", in, once, twice)
		}
	}
}

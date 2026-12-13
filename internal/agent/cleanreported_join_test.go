// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"strings"
	"testing"
)

// Dropping a hidden rune joins the characters on either side: "alice@\x00x.test"
// cleans to "alice@x.test". Redaction ran before the strip, so the joined
// address (and a credential name joined the same way) reached the commit
// subject and PR body unredacted, and only a second pass saw it — the
// non-idempotence the control journal fixed by re-redacting after Display.
func TestCleanReportedLineRedactsJoinedText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"SUBJECT: fix: mail alice@\x00example.com about it\n", "fix: mail [redacted] about it"},
		{"SUBJECT: fix: mail alice\u200b@example.com about it\n", "fix: mail [redacted] about it"},
		{"SUBJECT: token\x1f=abcdefghijklmnop\n", "token=[redacted]"},
	}
	for _, c := range cases {
		if got := ParseSubject([]byte(c.in)); got != c.want {
			t.Errorf("ParseSubject(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	notes := ParseFileNotes([]byte("PATH: a/b.go: ping alice\u200b@example.com please\n"))
	if len(notes) != 1 || !strings.Contains(notes[0].Note, "[redacted]") || strings.Contains(notes[0].Note, "@") {
		t.Fatalf("joined address survived in note: %+v", notes)
	}
}

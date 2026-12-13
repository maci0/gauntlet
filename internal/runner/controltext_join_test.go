// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"strings"
	"testing"
)

// Display strips the control byte inside "tok\x00en=", joining it to
// "token=" only after RedactSecrets already ran, so the credential reached
// the journal whole and was redacted only on restore — the same join the
// email pass below Display was re-run for, here for secrets.
func TestControlTextRedactsSecretJoinedByDisplay(t *testing.T) {
	for _, in := range []string{
		"tok\x00en=abcdefghijklmnop",
		"--api-key\x00 abcdefghijklmnop",
		"0@\x120",
	} {
		once := controlText(in)
		if strings.Contains(once, "abcdefghijklmnop") {
			t.Errorf("controlText(%q) = %q: joined secret survived", in, once)
		}
		if strings.Contains(once, "@") && !strings.Contains(once, "[redacted]") {
			t.Errorf("controlText(%q) = %q: joined address survived", in, once)
		}
		if twice := controlText(once); twice != once {
			t.Errorf("controlText not idempotent on %q: %q then %q", in, once, twice)
		}
	}
}

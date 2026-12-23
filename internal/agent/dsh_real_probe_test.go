// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDefaultDumpDshConfigRunsTheRealProbe: every other dsh probe test
// stubs dumpDshConfig, so defaultDumpDshConfig itself (the argv it
// builds, the bounded capture, and the error wrapping) ran in no test.
// A regression there (wrong --profile/--dump-config args, stderr dropped,
// unbounded output accepted) passed the whole suite while real launches
// failed to resolve a bare dsh:model. This drives the real function
// against a scripted launcher on disk.
func TestDefaultDumpDshConfigRunsTheRealProbe(t *testing.T) {
	// Every script refuses any argv other than the real probe's, so a
	// regression in the arguments defaultDumpDshConfig builds fails here
	// instead of passing on a script that ignores its arguments.
	argCheck := `case " $* " in *" --profile headless --dump-config "*) ;; *) echo "bad argv: $@" >&2; exit 9;; esac` + "\n"
	script := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "fake-dsh")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+argCheck+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	goodDump := `
plugins:
  - id: agent-default-model
    provider: "deepseek"
    model: 'chat'
`
	for _, tc := range []struct {
		name    string
		body    string
		want    string
		wantErr string
	}{
		{
			name: "provider parsed from a successful dump",
			body: "printf '%s' '" + strings.ReplaceAll(goodDump, "'", "'\"'\"'") + "'\n",
			want: "deepseek",
		},
		{
			name:    "a failing launcher names its stderr",
			body:    "echo 'no such profile' >&2\nexit 3\n",
			wantErr: "no such profile",
		},
		{
			name:    "a dump with no provider is an error, not an empty provider",
			body:    "echo 'plugins: []'\n",
			wantErr: "no agent-default-model provider",
		},
		{
			// The cap is 4 MiB; a launcher printing past it must be
			// refused rather than buffered whole into memory.
			name:    "oversize output is refused",
			body:    "head -c 5000000 /dev/zero | tr '\\0' 'x'\n",
			wantErr: "exceeded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := defaultDumpDshConfig(t.Context(), []string{script(t, tc.body)})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("defaultDumpDshConfig = %q, %v; want error containing %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("defaultDumpDshConfig = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	// A missing launcher is an error naming the binary, not a silent
	// empty provider a caller would launch with.
	if got, err := defaultDumpDshConfig(t.Context(), []string{filepath.Join(t.TempDir(), "absent-dsh")}); err == nil || got != "" || !strings.Contains(err.Error(), "absent-dsh") {
		t.Fatalf("missing launcher = %q, %v; want an error naming it", got, err)
	}
}

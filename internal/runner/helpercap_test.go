// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// TestCommitNowStopsAtItsHelperBudget pins the standalone commit ceiling:
// the launch offer gauntlet makes for a dirty tree is an agent launch like
// any other, so a runaway commit step is stopped from its own usage
// envelope instead of running to its timeout, and its spend joins the
// run tally.
func TestCommitNowStopsAtItsHelperBudget(t *testing.T) {
	repo := testRepo(t)
	if err := os.WriteFile(repo+"/main.go", []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	bin := map[string]string{
		"claude": fakeAgent(t, binDir, "claude", `
echo '{"usage":{"output_tokens":4000}}'
i=0
while [ $i -lt 300 ]; do
  echo '{"usage":{"output_tokens":4000}}'
  i=$((i+1))
done
exit 0`),
	}

	var run Tokens
	start := time.Now()
	err := CommitNow(context.Background(), CommitOpts{
		Dir: repo, Agent: agent.Spec{Tool: "claude"}, Bin: bin,
		Timeout: 30 * time.Second, TokenBudget: 1000, RunTokens: &run, Stream: true,
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("runaway commit step must fail")
	}
	if !strings.Contains(err.Error(), "stopped after spending") {
		t.Fatalf("want an over-budget stop, got %v after %s", err, elapsed)
	}
	if got := run.Total(); got < 1000 {
		t.Fatalf("run tally = %d, want the helper spend counted (>=1000)", got)
	}
}

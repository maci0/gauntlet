// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// docs/RUNS.md tells an operator to take the state tree's backup with the shell
// block printed there, and to run the restore commands after changing the
// archive job or on a schedule, because a backup that has only been written has
// not been proven restorable. `tar` exits non-zero on a member that is not there
// and refuses to write an empty archive, so naming `runs` unconditionally
// fails on a fresh machine and on a state root whose history is only in the
// quarantine — the copy of that machine's history that never happens, in a log
// nobody reads.
//
// This runs the block as written, against every shape a state root takes:
// nothing recorded yet, a listed run, a history the keep bound moved into the
// quarantine, and all three members at once. A change to the page that breaks
// any of them fails here rather than at the first restore.

// shBlockInSection extracts the ```sh block holding anchor inside the
// "### Backup and restore" section. before reports the missing-anchor
// failure; kind names the block in the unclosed / not-in-block failures.
func shBlockInSection(t *testing.T, anchor, before, kind string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "RUNS.md"))
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(data), "### Backup and restore")
	if at < 0 {
		t.Fatal("docs/RUNS.md has no backup and restore section")
	}
	rest := string(data)[at:]
	prefix, _, ok := strings.Cut(rest, anchor)
	if !ok {
		t.Fatal(before)
	}
	start := strings.LastIndex(prefix, "```sh")
	if start < 0 {
		t.Fatalf("the %s recipe is not inside a shell block", kind)
	}
	body := rest[start+len("```sh"):]
	block, _, ok := strings.Cut(body, "```")
	if !ok {
		t.Fatalf("the %s block is not closed", kind)
	}
	return strings.TrimSpace(block)
}

// backupRecipe extracts the ```sh block that takes the state-tree archive.
// The section opens with the reviewed repository's git, which is a different
// backup and a different destination, so the block is anchored on the line
// that reads the state root rather than on the first fence: the archive is
// the block whose first command resolves GAUNTLET_HOME.
func backupRecipe(t *testing.T) string {
	t.Helper()
	return shBlockInSection(t, "archive=/path/on/other-storage/gauntlet-state.tgz",
		"the backup section documents no state-tree archive recipe", "state-tree")
}

// runBackupRecipe runs the recipe with the two paths it reads pointed at
// scratch: GAUNTLET_HOME at a state tree this test built, and the archive
// itself beside it. The recipe writes nothing else, and the variables are set
// through the environment rather than by editing the text, so what runs is the
// block as the page prints it.
func runBackupRecipe(t *testing.T, state string) (string, error) {
	t.Helper()
	archive := filepath.Join(filepath.Dir(state), "gauntlet-state.tgz")
	ctx := t.Context()
	cmd := exec.CommandContext(ctx, "sh", "-c", backupRecipeFor(t, state, archive))
	cmd.Env = append(os.Environ(), "GAUNTLET_HOME="+state)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestBackupRecipeArchivesEveryShapeOfStateTree(t *testing.T) {
	shard := filepath.Join("runs", "2026-08-25")

	for _, tc := range []struct {
		name  string
		build func(t *testing.T, state string)
		want  []string
	}{
		{
			// A machine whose only history is in the quarantine, and one
			// installed minutes ago with nothing in it: the two shapes a
			// recipe naming `runs` unconditionally cannot take.
			name:  "nothing recorded yet",
			build: func(*testing.T, string) {},
			// An empty state tree writes no archive and exits 1: a scheduled
			// job that exited 0 here would report a healthy backup holding
			// nothing, so silence is the failure, not the empty tree.
			want: nil,
		},
		{
			name: "a listed run and no quarantine",
			build: func(t *testing.T, state string) {
				makeJournal(t, state, filepath.Join(shard, "20260825T131500Z-a91f.jsonl"))
			},
			want: []string{filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl")},
		},
		{
			// A run past the --keep-runs bound leaves runs/, and a machine
			// whose whole history is quarantine has no runs/ at all. The
			// journal the bound moved is still recoverable state, so a
			// recipe naming `runs` unconditionally fails here rather than
			// archiving the quarantine.
			name: "history only in the quarantine",
			build: func(t *testing.T, state string) {
				makeJournal(t, state, filepath.Join("pruned", "2026-07-01",
					"20260701T090000Z-b22e.jsonl"))
			},
			want: []string{filepath.Join("pruned", "2026-07-01", "20260701T090000Z-b22e.jsonl")},
		},
		{
			name: "history, quarantine, index, custom agents, and a saved preset",
			build: func(t *testing.T, state string) {
				makeJournal(t, state, filepath.Join(shard, "20260825T131500Z-a91f.jsonl"))
				makeJournal(t, state, filepath.Join("pruned", "2026-07-01",
					"20260701T090000Z-b22e.jsonl"))
				// The index row carries args, exit_code, and elapsed_s that
				// only Close records, so the archive has to hold the file
				// itself: a rebuild from the journals never reproduces them.
				if err := os.WriteFile(filepath.Join(state, "index.jsonl"),
					[]byte(`{"run_id":"20260825T131500Z-a91f","args":["--agent","x"],"exit_code":0,"elapsed_s":12}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(state, "agents.json"), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				makeJournal(t, state, filepath.Join("presets", "nightly.json"))
			},
			want: []string{
				filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"),
				filepath.Join("pruned", "2026-07-01", "20260701T090000Z-b22e.jsonl"),
				"index.jsonl",
				"agents.json",
				filepath.Join("presets", "nightly.json"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			state := filepath.Join(dir, "state")
			if err := os.MkdirAll(state, 0o700); err != nil {
				t.Fatal(err)
			}
			tc.build(t, state)

			out, err := runBackupRecipe(t, state)

			archive := filepath.Join(dir, "gauntlet-state.tgz")
			if tc.want == nil {
				// Nothing recorded: `tar` refuses an archive with no
				// members, so the page writes none and exits 1, naming
				// the empty tree on stderr — the scheduled-job failure
				// an exit 0 would have hidden.
				if err == nil {
					t.Fatalf("the recipe exited 0 on an empty state tree:\n%s", out)
				}
				if !strings.Contains(out, "state tree empty") {
					t.Fatalf("the empty-tree failure did not name itself:\n%s", out)
				}
				if _, serr := os.Stat(archive); serr == nil {
					t.Fatalf("the recipe wrote an archive of an empty state tree: %s", archive)
				}
				return
			}
			if err != nil {
				t.Fatalf("the documented recipe failed on %s: %v\n%s", tc.name, err, out)
			}
			if _, err := os.Stat(archive); err != nil {
				t.Fatalf("the recipe wrote no archive: %v", err)
			}
			// The archive has to hold what the state tree holds, read back
			// the way a restore reads it: a listing the recipe never printed
			// is a table of contents, not proof that the members arrived.
			listed, err := exec.Command("tar", "-tzf", archive).Output()
			if err != nil {
				t.Fatalf("the archive does not read back: %v", err)
			}
			for _, member := range tc.want {
				if !strings.Contains(string(listed), member) {
					t.Errorf("the archive does not hold %s:\n%s", member, listed)
				}
			}
		})
	}
}

// makeJournal writes one journal-shaped file at a relative path under the
// state tree, which is what the archive is taken over.
func makeJournal(t *testing.T, state, rel string) {
	t.Helper()
	path := filepath.Join(state, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"ev":"run_start","ts":"2026-08-25T13:15:00Z","dir":"/repo"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestBackupRecipeKeepsTheLastGoodArchive pins the write the recipe used to
// do. `tar -czf "$archive"` opens the destination for writing, so the archive
// it is about to replace is truncated before a byte of the new one lands: a
// run cut by a full disk, a crash, or a `kill` leaves a `.tgz` that opens and
// stops, in the one place the previous good copy was. The `tar -tzf` check
// came after the damage, so it verified a file the job had already ruined.
//
// What the destination may hold is the previous archive or the new one, never
// half of one. That is what building into a temporary beside it and renaming
// after it reads back buys, and this points the recipe at a `tar` that writes
// a cut archive and fails, which is what an interrupted job leaves behind.
func TestBackupRecipeKeepsTheLastGoodArchive(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	// Random bytes, not a repeated line: gzip compresses a repetition down to
	// a fraction of its size, and a second archive that is only slightly
	// larger is written before a kill can land in the middle of it.
	blob := make([]byte, 1<<20)
	if _, err := rand.Read(blob); err != nil {
		t.Fatal(err)
	}
	makeBlob(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"), blob)

	// A first, good archive at the destination: what an operator restores
	// from today.
	if out, err := runBackupRecipe(t, state); err != nil {
		t.Fatalf("the first run of the recipe failed: %v\n%s", err, out)
	}
	archive := filepath.Join(dir, "gauntlet-state.tgz")
	good, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("the recipe wrote no archive: %v", err)
	}
	listed, err := exec.Command("tar", "-tzf", archive).Output()
	if err != nil {
		t.Fatalf("the first archive does not read back: %v", err)
	}
	if !strings.Contains(string(listed), "20260825T131500Z-a91f.jsonl") {
		t.Fatalf("the first archive does not hold the journal it archived:\n%s", listed)
	}

	// A successful second run keeps the first archive beside the
	// destination before the rename replaces it, so a verified archive of
	// the wrong tree leaves one generation to restore from.
	if out, err := runBackupRecipe(t, state); err != nil {
		t.Fatalf("the second run of the recipe failed: %v\n%s", err, out)
	}
	prev, err := os.ReadFile(archive + ".prev")
	if err != nil {
		t.Fatalf("the second run kept no previous archive: %v", err)
	}
	if !bytes.Equal(prev, good) {
		t.Fatalf("the kept previous archive is %d bytes, not the first good archive", len(prev))
	}
	// The failed-write leg below compares against the destination the
	// second run left, so the first run's bytes are no longer the baseline.
	if second, rerr := os.ReadFile(archive); rerr == nil {
		good = second
	}

	// A state tree the next run cannot archive: the second job writes half an
	// archive and fails, which is what a destination that filled up does.
	makeBlob(t, state, filepath.Join("runs", "2026-08-25", "20260825T140000Z-b33f.jsonl"),
		make([]byte, 8<<20))

	cut := t.TempDir()
	stub := filepath.Join(cut, "tar")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+
		"# tar, standing in for a destination that filled up: it writes a cut\n"+
		"# archive and fails, which is what an interrupted job leaves behind.\n"+
		"out=\n"+
		"while [ \"$#\" -gt 0 ]; do\n"+
		"  case $1 in -czf|-cf|-f) out=$2; shift 2; continue;; esac\n"+
		"  shift\n"+
		"done\n"+
		"cat >/dev/null\n"+
		"printf 'not a gzip stream' >\"$out\"\n"+
		"exit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	recipe := backupRecipeFor(t, state, archive)
	cmd := exec.CommandContext(t.Context(), "sh", "-c", recipe)
	// The stub has to come first on PATH, and a shell reads the first PATH in
	// its environment rather than the last, so the inherited one is dropped
	// rather than appended after.
	cmd.Env = append(without(os.Environ(), "PATH="), "GAUNTLET_HOME="+state, "PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the failing archive job reported success, so nothing checked it:\n%s", out)
	}

	after, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("the failed run removed the archive at the destination: %v", err)
	}
	if !bytes.Equal(after, good) {
		t.Fatalf("the failed run replaced a good archive with %d bytes of a new one, "+
			"so the copy that read back a moment ago is gone", len(after))
	}
	// Nothing half-written is left where a later run could mistake it for a
	// second copy worth restoring.
	if left := partialsBeside(t, archive); len(left) != 0 {
		t.Errorf("the failed run left %v beside the archive", left)
	}
	if _, err := exec.Command("tar", "-tzf", archive).Output(); err != nil {
		t.Fatalf("the archive at the destination does not read back: %v", err)
	}
}

// TestBackupRecipeRefusesAnUnrecordedArchive pins the records around the rename.
// `mv` puts the new archive's name in the destination directory and returns,
// and that directory entry is what a reboot reads: until it is synced, a power
// cut loses the copy this job just checked and reports as written, with the
// previous archive already replaced. Syncing only the entry records the name
// pointing at blocks a power cut may never have flushed, so the recipe syncs
// the temporary's bytes before the rename as well. It records both and treats
// a failed record as a failed job, which is what this stands in for: the sync
// stub fails the first call, which is the bytes record, so the rename never
// happens and the previous archive is untouched.
func TestBackupRecipeRefusesAnUnrecordedArchive(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	makeJournal(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))
	archive := filepath.Join(dir, "gauntlet-state.tgz")
	// A previous good archive at the destination: what an operator restores
	// from today, and what a failed bytes record must not replace.
	good := []byte("previous good archive\n")
	if err := os.WriteFile(archive, good, 0o600); err != nil {
		t.Fatal(err)
	}

	cut := t.TempDir()
	log := filepath.Join(dir, "sync.log")
	if err := os.WriteFile(filepath.Join(cut, "sync"), []byte("#!/bin/sh\n"+
		"# sync, standing in for the archive records: it notes that it was\n"+
		"# asked, then fails, which is bytes a reboot will not remember.\n"+
		"printf '%s\n' \"$*\" >>'"+log+"'\n"+
		"exit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", backupRecipeFor(t, state, archive))
	cmd.Env = append(without(os.Environ(), "PATH="), "GAUNTLET_HOME="+state, "PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("a job that could not record the archive reported success:\n%s", out)
	}
	asked, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the recipe never asked to record the archive: %v", err)
	}
	// The bytes record names the temporary beside the destination; a rename
	// before it would record a name pointing at blocks nothing flushed.
	if !strings.Contains(string(asked), archive+".") || !strings.Contains(string(asked), ".partial") {
		t.Errorf("the recipe recorded %q, want the temporary archive's bytes before the rename", asked)
	}
	after, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("the failed record removed the archive at the destination: %v", err)
	}
	if string(after) != string(good) {
		t.Fatal("an unrecorded archive replaced the previous good copy, so the copy that read back a moment ago is gone")
	}
	if left := partialsBeside(t, archive); len(left) != 0 {
		t.Errorf("the failed record left %v beside the archive", left)
	}
}

// TestBackupRecipeRecordsTheRenamedArchive is the second half of the record:
// a sync that records the bytes and then fails on the directory record has
// already renamed, so the destination holds the new archive and the job must
// still report failure rather than claiming a durable backup.
func TestBackupRecipeRecordsTheRenamedArchive(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	makeJournal(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))
	archive := filepath.Join(dir, "gauntlet-state.tgz")

	cut := t.TempDir()
	log := filepath.Join(dir, "sync.log")
	n := filepath.Join(cut, "n")
	if err := os.WriteFile(filepath.Join(cut, "sync"), []byte("#!/bin/sh\n"+
		"# sync, standing in for the archive records: the first call records\n"+
		"# the bytes and succeeds; the second, the directory entry, fails.\n"+
		"printf '%s\n' \"$*\" >>'"+log+"'\n"+
		"c=$(cat '"+n+"' 2>/dev/null || printf 0)\n"+
		"c=$((c+1)); printf %s \"$c\" >'"+n+"'\n"+
		"[ \"$c\" -ge 2 ] && exit 1\n"+
		"exit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", backupRecipeFor(t, state, archive))
	cmd.Env = append(without(os.Environ(), "PATH="), "GAUNTLET_HOME="+state, "PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("a job that could not record the rename reported success:\n%s", out)
	}
	asked, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the recipe never asked to record the archive: %v", err)
	}
	if !strings.Contains(string(asked), "-f "+dir) {
		t.Errorf("the recipe recorded %q, want the directory holding the archive after the rename", asked)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("the rename happened and the archive is not at the destination: %v", err)
	}
	if left := partialsBeside(t, archive); len(left) != 0 {
		t.Errorf("the failed record left %v beside the archive", left)
	}
}

// backupRecipeFor is the recipe as the page prints it with its placeholders
// pointed at scratch: the block names its own output path, so nothing reaches
// the path the documentation shows as one, and the placeholders a reader
// substitutes are the page's job to explain rather than paths a test honours.
func backupRecipeFor(t *testing.T, state, archive string) string {
	t.Helper()
	recipe := strings.ReplaceAll(backupRecipe(t), "/path/on/other-storage/gauntlet-state.tgz", archive)
	recipe = strings.ReplaceAll(recipe, "/path/to/empty-restore", filepath.Join(filepath.Dir(state), "restored"))
	recipe = strings.ReplaceAll(recipe, "/path/to/repo", state)
	return recipe
}

// makeBlob writes one journal-shaped file of exactly the given bytes at a
// relative path under the state tree, which the archive is taken over.
func makeBlob(t *testing.T, state, rel string, body []byte) {
	t.Helper()
	path := filepath.Join(state, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

// without drops every environment entry whose name matches prefix, so a caller
// can set one of its own and have the shell read that one rather than the
// first copy it was handed.
func without(env []string, prefix string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// TestBackupRecipeGivesOverlappingJobsTheirOwnTemporary pins the process id in
// the recipe's temporary name. Two jobs that overlap on one schedule - a timer
// that fired late and the next one starting on time - would share a temporary
// named after the archive, and the first to finish renames away a file the
// second is still appending to: the destination then holds an archive another
// job is still writing, which is the same cut copy the atomic write was added
// to prevent.
//
// The two jobs start together over a state tree big enough that both are still
// writing when the directory is read, and the read looks for two temporaries.
// A shared name cannot show two at once: the first job's rename takes the only
// one away.
func TestBackupRecipeGivesOverlappingJobsTheirOwnTemporary(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	// Random bytes for the blob the delegated tar archives; the overlap
	// itself is staged by the stub below, not by this size.
	blob := make([]byte, 48<<20)
	if _, err := rand.Read(blob); err != nil {
		t.Fatal(err)
	}
	makeBlob(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"),
		blob)

	archive := filepath.Join(dir, "gauntlet-state.tgz")
	recipe := backupRecipeFor(t, state, archive)
	// A tar stub that holds both jobs inside their write until the test
	// has read the directory: it creates its output, signals that the
	// job is writing, waits for the release, then delegates to the real
	// tar so the archive is whole. The overlap is staged by the stub's
	// own signal, not by how long 48 MiB takes to compress on this
	// machine: a fast machine finished both jobs and showed at most one
	// temporary, and the poll expired as if the recipe shared a name.
	stubDir := t.TempDir()
	realTar, err := exec.LookPath("tar")
	if err != nil {
		t.Skip("tar is required")
	}
	stub := "#!/bin/sh\n" +
		"out=\n" +
		"prev=\n" +
		"for a in \"$@\"; do\n" +
		"  [ \"$prev\" = -czf ] && out=$a\n" +
		"  prev=$a\n" +
		"done\n" +
		"[ -n \"$out\" ] || exec '" + realTar + "' \"$@\"\n" +
		": > \"$out\"\n" +
		"printf 'x\\n' >>'" + dir + "/writing'\n" +
		"while [ ! -e '" + dir + "/release' ]; do sleep 0.02; done\n" +
		"exec '" + realTar + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(stubDir, "tar"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			cmd := exec.CommandContext(t.Context(), "sh", "-c", recipe)
			cmd.Env = append(without(os.Environ(), "PATH="), "GAUNTLET_HOME="+state, "PATH="+stubDir+":"+os.Getenv("PATH"))
			cmd.CombinedOutput()
		})
	}

	// Wait until both jobs are inside their write, then read the
	// directory: the moment one job renames away the other's file
	// cannot have passed, because neither has written a byte to its
	// temporary yet.
	deadline := time.Now().Add(30 * time.Second)
	peak := 0
	for time.Now().Before(deadline) {
		peak = len(partialsBeside(t, archive))
		if peak == 2 {
			break
		}
		// A job that failed before its stub ran leaves no temporary
		// and never signals: stop waiting once both are gone.
		writing, werr := os.ReadFile(filepath.Join(dir, "writing"))
		if werr == nil && strings.Count(string(writing), "\n") == 2 {
			peak = len(partialsBeside(t, archive))
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	if peak != 2 {
		t.Errorf("%d temporaries beside the archive while two jobs ran, want 2: "+
			"the recipe writes through one name, so one job renames away the other's copy",
			peak)
	}
	// Whatever the overlap did, one whole archive is at the destination.
	if _, err := exec.Command("tar", "-tzf", archive).Output(); err != nil {
		t.Fatalf("the archive at the destination does not read back: %v", err)
	}
	if left := partialsBeside(t, archive); len(left) != 0 {
		t.Errorf("%v left beside the archive after both jobs finished", left)
	}
}

// TestBackupRecipeFindsTheLegacyRoot pins the root resolution against
// gauntlethome.Dir: a tree a failed migration left at $HOME/.gauntlet is the
// root in use until the XDG root exists, so a recipe resolving only the XDG
// path archives nothing while the history sits in the old tree. The recipe
// runs with GAUNTLET_HOME unset, HOME at the scratch tree holding only the
// legacy root, and the archive beside it.
func TestBackupRecipeFindsTheLegacyRoot(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	legacy := filepath.Join(home, ".gauntlet")
	makeJournal(t, legacy, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))

	archive := filepath.Join(dir, "gauntlet-state.tgz")
	recipe := strings.ReplaceAll(backupRecipe(t),
		"/path/on/other-storage/gauntlet-state.tgz", archive)
	recipe = strings.ReplaceAll(recipe, "/path/to/empty-restore", filepath.Join(dir, "restored"))
	recipe = strings.ReplaceAll(recipe, "/path/to/repo", home)
	cmd := exec.CommandContext(t.Context(), "sh", "-c", recipe)
	cmd.Env = append(without(without(os.Environ(), "GAUNTLET_HOME="), "XDG_STATE_HOME="),
		"HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the recipe failed on a legacy-only tree: %v\n%s", err, out)
	}
	listed, err := exec.Command("tar", "-tzf", archive).Output()
	if err != nil {
		t.Fatalf("the legacy tree archived nothing readable: %v\n%s", err, out)
	}
	if !strings.Contains(string(listed), "20260825T131500Z-a91f.jsonl") {
		t.Errorf("the archive does not hold the legacy journal:\n%s", listed)
	}
}

// TestBackupRecipeRefusesARootDirRefuses pins the resolution against
// gauntlethome.Dir for the spellings Dir refuses: a bare ~ or a ~user falls
// back to ./.gauntlet beside the working directory, so a recipe honouring
// the literal value archives a tree the CLI never journalled to, or finds
// nothing there and calls it an empty tree. A ~/... value Dir expands, so
// the recipe expands it too and archives that tree.
func TestBackupRecipeRefusesARootDirRefuses(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	state := filepath.Join(home, "state")
	makeJournal(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))
	archive := filepath.Join(dir, "gauntlet-state.tgz")
	recipe := backupRecipeFor(t, state, archive)

	run := func(gauntletHome string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-c", recipe)
		cmd.Env = append(without(os.Environ(), "GAUNTLET_HOME="),
			"HOME="+home, "GAUNTLET_HOME="+gauntletHome)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// ~/... is a value Dir expands to the home directory, so the recipe
	// archives the tree it names rather than falling back.
	out, err := run("~/state")
	if err != nil {
		t.Fatalf("the recipe refused a ~/ GAUNTLET_HOME Dir expands: %v\n%s", err, out)
	}
	if listed, lerr := exec.Command("tar", "-tzf", archive).Output(); lerr != nil {
		t.Fatalf("the ~/ archive does not read back: %v\n%s", lerr, out)
	} else if !strings.Contains(string(listed), "20260825T131500Z-a91f.jsonl") {
		t.Errorf("the ~/ archive does not hold the journal:\n%s", listed)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}

	// A bare ~ and a ~user are the spellings Dir refuses: the run journals
	// beside the working directory instead, so the job must refuse too
	// rather than archive $HOME itself or nothing at all. Plant a runs/ tree
	// under HOME so expanding the bare ~ would archive it and succeed.
	makeJournal(t, home, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))
	for _, refused := range []string{"~", "~other/state"} {
		out, err := run(refused)
		if err == nil {
			t.Errorf("the recipe accepted GAUNTLET_HOME=%q, which Dir refuses: %s", refused, out)
		}
		if _, serr := os.Stat(archive); !os.IsNotExist(serr) {
			t.Errorf("GAUNTLET_HOME=%q wrote an archive, so a refused root read as backed up", refused)
			os.Remove(archive)
		}
	}

	// A relative value Dir makes absolute against the working directory, so
	// a job started there archives that tree rather than a literal relative
	// path resolved wherever the scheduler happened to start it.
	out, err = run("home/state")
	if err != nil {
		t.Fatalf("the recipe refused a relative GAUNTLET_HOME Dir absolutises: %v\n%s", err, out)
	}
	listed, lerr := exec.Command("tar", "-tzf", archive).Output()
	if lerr != nil {
		t.Fatalf("the relative archive does not read back: %v\n%s", lerr, out)
	}
	if !strings.Contains(string(listed), "20260825T131500Z-a91f.jsonl") {
		t.Errorf("the relative archive does not hold the journal:\n%s", listed)
	}
}

// bsdSyncDir returns a directory holding a sync stub with BSD sync semantics:
// every operand form is a usage error, a bare invocation succeeds.
func bsdSyncDir(t *testing.T, bare string) string {
	t.Helper()
	cut := t.TempDir()
	if err := os.WriteFile(filepath.Join(cut, "sync"), []byte("#!/bin/sh\n"+
		"if [ $# -ne 0 ]; then echo 'usage: sync' >&2; exit 1; fi\n"+
		"printf 'bare\\n' >>'"+bare+"'\n"+
		"exit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return cut
}

// TestBackupRecipeRecordsOnBSDSync pins the probe's BSD branch. The GNU
// operand forms the recipe used to call directly are usage errors there,
// on a claimed platform.
func TestBackupRecipeRecordsOnBSDSync(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	makeJournal(t, state, filepath.Join("runs", "2026-08-25", "20260825T131500Z-a91f.jsonl"))
	archive := filepath.Join(dir, "gauntlet-state.tgz")
	cut := bsdSyncDir(t, filepath.Join(dir, "bare-syncs"))
	cmd := exec.CommandContext(t.Context(), "sh", "-c", backupRecipeFor(t, state, archive))
	cmd.Env = append(without(os.Environ(), "PATH="),
		"GAUNTLET_HOME="+state, "PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the recipe failed on a host whose sync takes no operands: %v\n%s", err, out)
	}
	asked, err := os.ReadFile(filepath.Join(dir, "bare-syncs"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(asked), "bare\n"); n != 2 {
		t.Errorf("the recipe recorded %d bare syncs, want 2 (bytes before the rename, directory after)", n)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatalf("the recipe wrote no archive on a BSD-sync host: %v", err)
	}
}

// TestBundleRecipeRecordsOnBSDSync pins the same probe in the bundle recipe.
func TestBundleRecipeRecordsOnBSDSync(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	dir := t.TempDir()
	repo, _ := gitRepo(t, "package main\n")
	bundle := filepath.Join(dir, "repo.bundle")
	cut := bsdSyncDir(t, filepath.Join(dir, "bare-syncs"))
	cmd := exec.CommandContext(t.Context(), "sh", "-c",
		bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-bsd")))
	cmd.Env = append(without(os.Environ(), "PATH="),
		"PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the recipe failed on a host whose sync takes no operands: %v\n%s", err, out)
	}
	asked, err := os.ReadFile(filepath.Join(dir, "bare-syncs"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(asked), "bare\n"); n != 2 {
		t.Errorf("the recipe recorded %d bare syncs, want 2 (bytes before the rename, directory after)", n)
	}
}

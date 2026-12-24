// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// brokenLanding is a checkout whose directory shut refuses writes, and a branch
// review that changes a file in it among others.
func brokenLanding(t *testing.T, moved bool) *Repo {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	r := newRepo(t)
	commit := func(message string) {
		t.Helper()
		gitIn(t, r.Dir, "add", "-A")
		gitIn(t, r.Dir, "commit", "-qm", message)
	}
	for _, name := range []string{"changed.txt", "deleted.txt", "sub/deleted.txt", "file-to-dir", "dir-to-file/x", "shut/x", "other.txt", "HEAD"} {
		put(t, "old "+name+"\n", r.Dir, name)
	}
	if err := os.Symlink("old", filepath.Join(r.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	commit("files")
	gitIn(t, r.Dir, "switch", "-qc", "review")
	gitIn(t, r.Dir, "rm", "-rq", "deleted.txt", "sub", "file-to-dir", "dir-to-file", "link")
	for _, name := range []string{"changed.txt", "file-to-dir/x", "dir-to-file", "new/deep/x", "shut/new.txt", "zz.txt"} {
		put(t, "new "+name+"\n", r.Dir, name)
	}
	if err := os.Symlink("new", filepath.Join(r.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	commit("review")
	gitIn(t, r.Dir, "switch", "-q", "main")
	if moved {
		put(t, "x\n", r.Dir, "moved.txt")
		commit("moved")
	}
	shut := filepath.Join(r.Dir, "shut")
	if err := os.Chmod(shut, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
	return r
}

// entries lists every file and directory of the checkout with what it holds.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	var list []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return fs.SkipDir
		}
		line := strings.TrimPrefix(p, dir)
		switch d.Type() {
		case 0:
			line += ": " + readFile(t, p)
		case fs.ModeSymlink:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			line += " -> " + link
		}
		list = append(list, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// A merge git gives up on halfway leaves nothing of the review in the user's
// checkout, where the next commit would take it. The user's files stay.
func TestMergeGivenUpLeavesTheCheckoutAsItWas(t *testing.T) {
	for name, moved := range map[string]bool{"fast-forward": false, "merge": true, "line ends": true} {
		t.Run(name, func(t *testing.T) {
			r := brokenLanding(t, moved)
			if name == "line ends" {
				shIn(t, r.Dir, "git config core.autocrlf true; chmod 755 shut; git ls-files | xargs rm; git checkout -q -- .; chmod 555 shut")
			}
			put(t, "mine\n", r.Dir, "mine.txt")
			put(t, "edited\n", r.Dir, "other.txt")
			before, status := entries(t, r.Dir), gitOut(t, r.Dir, "status", "--porcelain")

			mr := r.Merge(t.Context(), "review", "land")
			if mr.Merged || mr.Conflict || !strings.Contains(mr.Detail, "shut/new.txt") || strings.Contains(mr.Detail, "left") {
				t.Errorf("Merge = %+v, want a failure over shut/new.txt with nothing left", mr)
			}
			if got := entries(t, r.Dir); !slices.Equal(got, before) {
				t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain"); got != status {
				t.Errorf("status is %q, was %q", got, status)
			}
			if err := os.Chmod(filepath.Join(r.Dir, "shut"), 0o755); err != nil {
				t.Fatal(err)
			}
			if mr := r.Merge(t.Context(), "review", "land"); !mr.Merged {
				t.Errorf("the next merge = %+v", mr)
			}
		})
	}
	t.Run("upstream", func(t *testing.T) {
		r := brokenLanding(t, false)
		before := entries(t, r.Dir)
		if err := r.FastForward(t.Context(), "review"); err == nil {
			t.Fatal("FastForward succeeded")
		}
		if got := entries(t, r.Dir); !slices.Equal(got, before) {
			t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
		}
	})
}

// Git writes the index before it moves the branch or notes the squash, and can
// still fail then. The review is staged by that time.
func TestMergeGivenUpAfterTheIndexLeavesNothingStaged(t *testing.T) {
	for name, tc := range map[string]struct {
		moved bool
		block string // what git fails over
		land  func(r *Repo) error
	}{
		"fast-forward": {false, "SQUASH_MSG/x", landReview},
		"merge":        {true, "SQUASH_MSG/x", landReview},
		"upstream": {false, "refs/heads/main.lock", func(r *Repo) error {
			return r.FastForward(context.Background(), "review")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := brokenLanding(t, tc.moved)
			if err := os.Chmod(filepath.Join(r.Dir, "shut"), 0o755); err != nil {
				t.Fatal(err)
			}
			put(t, "mine\n", r.Dir, "mine.txt")
			put(t, "edited\n", r.Dir, "other.txt")
			if name == "upstream" {
				gitIn(t, r.Dir, "add", "mine.txt")
			}
			before, status := entries(t, r.Dir), gitOut(t, r.Dir, "status", "--porcelain")
			put(t, "", r.Dir, ".git", tc.block)

			if err := tc.land(r); err == nil || strings.Contains(err.Error(), "left") {
				t.Errorf("landing = %v, want a failure with nothing left", err)
			}
			if got := entries(t, r.Dir); !slices.Equal(got, before) {
				t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain"); got != status {
				t.Errorf("status is %q, was %q", got, status)
			}
		})
	}
}

// A merge git refuses or gives up on leaves the user's files alone, those it
// says nothing about as well.
func TestMergeGivenUpKeepsHiddenFiles(t *testing.T) {
	for name, hide := range map[string]string{
		"marked unchanged, in the way": "git update-index --assume-unchanged changed.txt; echo mine > changed.txt",
		"marked unchanged, beside it":  "git update-index --assume-unchanged other.txt; echo mine > other.txt",
		"ignored, in the way":          "echo zz.txt > .git/info/exclude; echo mine > zz.txt",
	} {
		for _, moved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, moved %t", name, moved), func(t *testing.T) {
				r := brokenLanding(t, moved)
				shIn(t, r.Dir, hide)
				if strings.HasSuffix(name, "in the way") {
					shIn(t, r.Dir, "chmod 755 shut")
				}
				before := entries(t, r.Dir)
				time.Sleep(30 * time.Millisecond)
				if mr := r.Merge(t.Context(), "review", "land"); mr.Merged || mr.Conflict {
					t.Errorf("Merge = %+v, want a refusal", mr)
				}
				if got := entries(t, r.Dir); !slices.Equal(got, before) {
					t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
				}
			})
		}
	}
}

// Git before 2.38 has only the merge in the checkout.
func TestMergeWithoutMergeTree(t *testing.T) {
	r := landingRepo(t)
	fakeGit(t, `for arg; do [ "$arg" != merge-tree ] || exit 129; done`)
	before := entries(t, r.Dir)
	if mr := r.Merge(t.Context(), "clash", "land"); !mr.Conflict || !strings.HasPrefix(mr.Detail, "CONFLICT") {
		t.Errorf("Merge = %+v, want a conflict", mr)
	}
	if got := entries(t, r.Dir); !slices.Equal(got, before) {
		t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
	}
	if err := landReview(r); err != nil {
		t.Error(err)
	}
	wantFiles(t, r, "main", "review.txt")
}

// A disk that takes no commit exits like a conflict, which no agent can resolve.
func TestMergeThatCannotBeWrittenIsNoConflict(t *testing.T) {
	r := landingRepo(t)
	fakeGit(t, `for arg; do [ "$arg" != commit-tree ] || { echo "error: unable to write file" >&2; exit 1; }; done`)
	if mr := r.Merge(t.Context(), "review", "land"); mr.Merged || mr.Conflict || !strings.Contains(mr.Detail, "unable to write") {
		t.Errorf("Merge = %+v, want a failure that is no conflict", mr)
	}
}

// The user can stage a file while a review lands, and hold the lock its commit
// needs. The review is taken back alone.
func TestMergeGivenUpKeepsWhatTheUserStagedMeanwhile(t *testing.T) {
	r := landingRepo(t)
	put(t, "mine\n", r.Dir, "mine.txt")
	before := entries(t, r.Dir)
	fakeGit(t, `for arg; do [ "$arg" != commit ] || { git add mine.txt; echo "index.lock: File exists" >&2; exit 128; }; done`)

	if err := landReview(r); err == nil || !strings.Contains(err.Error(), "index.lock") || strings.Contains(err.Error(), "left") {
		t.Errorf("landing = %v, want a failure over the lock with nothing left", err)
	}
	if got := entries(t, r.Dir); !slices.Equal(got, before) {
		t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
	}
	if got := gitOut(t, r.Dir, "status", "--porcelain"); got != "A  mine.txt" {
		t.Errorf("status is %q, want the user's file staged alone", got)
	}
	if !gone(filepath.Join(r.Dir, ".git", "SQUASH_MSG")) {
		t.Error("the user's next commit opens with the message of the merge")
	}
}

func landReview(r *Repo) error {
	if mr := r.Merge(context.Background(), "review", "land"); !mr.Merged {
		return errors.New(mr.Detail)
	}
	return nil
}

// What was in the way of a merge git refused is the user's, however much it
// looks like the review's.
func TestRefusedMergeTakesNothingBack(t *testing.T) {
	for name, block := range map[string]func(t *testing.T, dir string){
		"the same new file": func(t *testing.T, dir string) { put(t, "new zz.txt\n", dir, "zz.txt") },
		"an empty new file": func(t *testing.T, dir string) { put(t, "", dir, "zz.txt") },
		"an emptied file":   func(t *testing.T, dir string) { put(t, "", dir, "changed.txt") },
		"a deletion beside an edit": func(t *testing.T, dir string) {
			put(t, "edited\n", dir, "changed.txt")
			if err := os.Remove(filepath.Join(dir, "sub", "deleted.txt")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := brokenLanding(t, false)
			block(t, r.Dir)
			before := entries(t, r.Dir)
			// Past the lag mergeStart allows for.
			time.Sleep(30 * time.Millisecond)
			if mr := r.Merge(t.Context(), "review", "land"); mr.Merged || mr.Conflict {
				t.Fatalf("Merge = %+v, want a refusal", mr)
			}
			if got := entries(t, r.Dir); !slices.Equal(got, before) {
				t.Errorf("the checkout holds\n%q\nwant\n%q", got, before)
			}
		})
	}
}

// A file that changed under the merge is left, and named.
func TestTakeBackNamesWhatItLeaves(t *testing.T) {
	r := brokenLanding(t, false)
	start := mergeStart()
	put(t, "new z", r.Dir, "zz.txt") // cut off
	put(t, "someone else\n", r.Dir, "changed.txt")
	err := r.takeBack(context.Background(), "review", start)
	if err == nil || !strings.HasSuffix(err.Error(), "left in the checkout: changed.txt") {
		t.Errorf("takeBack = %v, want changed.txt named alone", err)
	}
	if _, err := os.Lstat(filepath.Join(r.Dir, "zz.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cut-off zz.txt is still there: %v", err)
	}
	if got := readFile(t, filepath.Join(r.Dir, "changed.txt")); got != "someone else\n" {
		t.Errorf("changed.txt holds %q", got)
	}
}

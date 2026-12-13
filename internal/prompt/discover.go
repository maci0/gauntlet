// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/safefile"
)

// reviewFileSuffix is what makes a markdown file a prompt. Discovery matches
// it three ways (the --prompt-dir listing, the tree walk, the git pathspec),
// and they have to agree or a prompt is found by one and missed by another.
const reviewFileSuffix = "-review.md"

// skipDirs are never walked when looking for project prompts: build output,
// dependency trees, and tool caches only ever hold copies. Every key is
// lowercased and every lookup folds, so "Pods" is skipped whichever case the
// volume holds it in: a case-insensitive macOS filesystem accepts both
// spellings, and a repository that carries one is one repository, not two.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	".next": true, "target": true, ".git": true, "__pycache__": true,
	".venv": true, "venv": true, ".tox": true, ".cache": true,
	".ruff_cache": true, ".pytest_cache": true, ".mypy_cache": true,
	".nox": true, ".hypothesis": true, ".eggs": true, "htmlcov": true,
	"bower_components": true, ".turbo": true, ".parcel-cache": true,
	".gradle": true, "pods": true, ".terraform": true,
}

// foldPath is fuzzy.FoldKey; see its comment for why the second
// composition matters.
func foldPath(s string) string { return fuzzy.FoldKey(s) }

// skipDir reports whether a directory name is one of skipDirs, folded.
//
// Exact hit first, then a lowercase-ASCII name needs no fold: its folded
// form is itself, so the exact miss above is definitive. Only a name
// carrying an uppercase or non-ASCII byte pays foldPath; that gate keeps
// the tree walk (one call per directory) off a ToLower+NFC allocation per
// name. Folding can only differ from the name itself when such a byte is
// present, and every skipDirs key is lowercase ASCII, so a name without
// one either hits above or folds to a non-key.
func skipDir(name string) bool {
	if skipDirs[name] {
		return true
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; c >= 0x80 || ('A' <= c && c <= 'Z') {
			return skipDirs[foldPath(name)]
		}
	}
	return false
}

// Discover maps review name to prompt for one target tree.
//
// The bundled prompts come first (from the binary, or from promptDir when one
// is given), then any *-review.md found in the project tree, except files git
// ignores. A project-local prompt wins over a bundled one of the same name;
// among project duplicates the first found in the walk (depth first,
// directories and files sorted) wins, silently when the copies are
// byte-identical. Symlinks are never followed: prompts must be regular files
// inside the tree, so a link cannot pull out-of-tree content into a
// permission-bypassed AI run.
//
// Warnings are display text for the user, already sanitized.
//
// A tree walk that did not finish returns its error rather than the prompts it
// reached. A set cut short is indistinguishable from the whole set, and the
// run behind it would quietly skip the reviews the walk never found. A single
// unreadable directory inside the tree is not that: the walk skips it and
// carries on, because nothing is discoverable in a corner it cannot read.
//
// The tree is read through one git handle. The listing and the ignore check
// are two questions about one repository, and a handle per question pays the
// per-repo safe-config overlay -- three git children -- twice.
func Discover(ctx context.Context, promptDir, projectRoot string) (Set, []string, error) {
	byName, warnings, err := seedSet(promptDir)
	if err != nil {
		return Set{}, warnings, err
	}

	repo := gitx.Open(projectRoot)
	candidates, err := walkProject(ctx, repo, projectRoot, promptDir)
	if err != nil {
		// A walk that stopped early found some of the project's prompts, and
		// the set built from them would read as the whole set. Say so instead.
		return Set{}, warnings, fmt.Errorf("cannot walk %s for project prompts: %w", projectRoot, err)
	}
	ignored := repo.CheckIgnore(ctx, candidates)
	warnings = append(warnings, addProjectPrompts(byName, candidates, ignored)...)

	return buildSet(byName), warnings, nil
}

// buildSet sorts the discovered review names and builds the fold index in
// sorted order so the first fold match wins deterministically in O(1) at Get.
func buildSet(byName map[string]Review) Set {
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	fuzzy.Sort(names)
	byFold := make(map[string]Review, len(names))
	for _, n := range names {
		key := fuzzy.FoldKey(n)
		if _, exists := byFold[key]; !exists {
			byFold[key] = byName[n]
		}
	}
	return Set{names: names, byName: byName, byFold: byFold}
}

// seedSet builds the starting set: an explicit --prompt-dir's files, or
// the bundled prompts when none is named. Discover and DiscoverBundled
// share it so the two cannot seed differently.
func seedSet(promptDir string) (map[string]Review, []string, error) {
	if promptDir != "" {
		return promptsFromDir(promptDir)
	}
	byName := map[string]Review{}
	for _, name := range BundledNames() {
		byName[name] = Review{Name: name, Origin: Bundled}
	}
	return byName, nil, nil
}

// DiscoverBundled builds the set from --prompt-dir or the bundled prompts
// only, without scanning a project tree. Callers that must bound the scan
// (the web configure screen, whose directory may be a huge non-repository
// tree) fall back to it when the full scan's context expires; a launch
// still runs the full Discover.
func DiscoverBundled(promptDir string) (Set, []string, error) {
	byName, warnings, err := seedSet(promptDir)
	if err != nil {
		return Set{}, warnings, err
	}
	return buildSet(byName), warnings, nil
}

// promptsFromDir reads an explicit --prompt-dir into a fresh set. It fails
// when the directory holds no prompt at all: a typo there must not silently
// fall back to the bundled set.
func promptsFromDir(promptDir string) (map[string]Review, []string, error) {
	entries, err := os.ReadDir(promptDir)
	if err != nil {
		return nil, nil, err
	}
	byName := map[string]Review{}
	var warnings []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, reviewFileSuffix) {
			continue
		}
		full := filepath.Join(promptDir, name)
		if !isRegularFile(full) {
			continue
		}
		stem := fuzzy.NFC(strings.TrimSuffix(name, ".md"))
		if !printableStem(stem) {
			warnings = append(warnings, "ignoring prompt whose name is not printable text: "+normalize.Sanitize(stripInvisible(full)))
			continue
		}
		// NFC and NFD spellings of one stem are one identity on a
		// case-insensitive or normalization-insensitive volume (macOS
		// hands out NFD), and Linux dirs can hold both files at once.
		// The map key is the NFC stem, so a second spelling would
		// silently overwrite the first; keep the first and say so,
		// as addProjectPrompts does for duplicates in the tree.
		if prev, dup := byName[stem]; dup {
			if !sameFile(prev.Path, full) {
				warnings = append(warnings, fmt.Sprintf(
					"conflicting duplicate prompt %q: using %s, ignoring %s",
					stem, normalize.Sanitize(prev.Path), normalize.Sanitize(full)))
			}
			continue
		}
		byName[stem] = Review{Name: stem, Path: full, Origin: Dir}
	}
	if len(byName) == 0 {
		return nil, warnings, fmt.Errorf("no *%s files found in: %s", reviewFileSuffix, promptDir)
	}
	return byName, warnings, nil
}

// addProjectPrompts folds the tree's own prompts into byName, in the order
// candidates came back, and reports what it did. A stem already claimed by an
// earlier candidate is left alone, so the first copy in the walk wins.
func addProjectPrompts(byName map[string]Review, candidates []string, ignored map[string]bool) []string {
	var warnings []string
	seen := map[string]string{} // name -> winning path
	for _, path := range candidates {
		if ignored[path] {
			continue
		}
		stem := fuzzy.NFC(strings.TrimSuffix(filepath.Base(path), ".md"))
		if !printableStem(stem) {
			warnings = append(warnings, "ignoring project prompt whose name is not printable text: "+normalize.Sanitize(stripInvisible(path)))
			continue
		}
		if prev, dup := seen[stem]; dup {
			// Byte-identical copies (vendored snapshots, staging dirs) are
			// harmless: first wins silently. Warn only when the ignored file
			// disagrees with the one in use, or cannot be compared.
			if !sameFile(prev, path) {
				warnings = append(warnings, fmt.Sprintf(
					"conflicting duplicate project prompt %q: using %s, ignoring %s",
					stem, normalize.Sanitize(prev), normalize.Sanitize(path)))
			}
			continue
		}
		if prev, shadows := byName[stem]; shadows && !sameContent(prev, path) {
			// A byte-identical copy (a vendored snapshot of the bundled set,
			// or this project's own prompt sources) changes nothing worth
			// reporting; only a divergent override is news.
			warnings = append(warnings, fmt.Sprintf("project prompt %s overrides the bundled one", normalize.Sanitize(path)))
		}
		seen[stem] = path
		byName[stem] = Review{Name: stem, Path: path, Origin: Project}
	}
	return warnings
}

// printableStem reports whether stem is a name a reader can see all of. The
// printable-text check rejects what sanitize would rewrite (controls, format
// characters, line and paragraph separators); the invisible-mark check
// rejects what it would leave standing but a terminal renders as nothing.
// Both have to pass: a name is a key the operator types back at --reviews
// and --exclude and reads out of a picker row, so a name that renders as
// another name is a name two reviews answer to.
func printableStem(stem string) bool {
	return normalize.Sanitize(stem) == stem && stripInvisible(stem) == stem
}

// stripInvisible drops the characters a renderer is told to pretend are
// absent but sanitize does not: Unicode's Default_Ignorable set minus the
// controls and format characters isControl already removes. What is left is
// a handful of marks and fillers — the combining grapheme joiner (U+034F),
// the Hangul choseong and jungseong fillers (U+115F, U+1160), the Khmer
// inherent vowels (U+17B4, U+17B5), the Mongolian free variation selectors
// (U+180B–U+180D), and the variation selectors (U+FE00–U+FE0F,
// U+E0100–U+E01EF). None is a control or a format character, so sanitize
// leaves every one of them standing, and every one renders as nothing: a
// prompt named "spoof" plus a variation selector lists, prints, and
// grid-renders exactly like "spoof" while remaining a different key, so the
// picker would show two reviews spelled the same and only one would answer
// the name an operator types. Stripping rather than only detecting also
// keeps the rejection warning from printing the mark back into the terminal
// the name was rejected for.
func stripInvisible(s string) string {
	if !strings.ContainsFunc(s, isInvisibleMark) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isInvisibleMark(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isInvisibleMark reports whether r is one of the Default_Ignorable
// characters that is neither a control nor a format character, the set
// stripInvisible's comment enumerates. A range test rather than a
// unicode.Categories lookup: Go's tables do not export the property, and
// the marks that carry it visibly (an accent, a vowel sign) are Mn like
// these and must stay acceptable.
func isInvisibleMark(r rune) bool {
	switch {
	case r == 0x034F, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5:
		return true
	case r >= 0x180B && r <= 0x180D:
		return true
	case r >= 0xFE00 && r <= 0xFE0F:
		return true
	case r >= 0xE0100 && r <= 0xE01EF:
		return true
	}
	return false
}

// isRegularFile reports whether path is a regular file. Lstat, not Stat: a
// symlink is never a prompt, and following one here is how out-of-tree content
// would reach a permission-bypassed run.
func isRegularFile(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// walkProject lists *-review.md files in the tree, skipping hidden and
// generated directories and anything inside promptDir.
//
// The walk takes the caller's git handle rather than opening one: discovery
// asks the same repository a second question (CheckIgnore), and the handle is
// where the safe-config overlay lives, so a second handle rebuilds it.
//
// A git repository is asked for the files by name: walking every directory
// just to find a handful of prompts is the startup cost that misses the
// sub-100ms first-output budget on a large tree. The walk remains the
// fallback when git is missing or the directory is not a repository.
func walkProject(ctx context.Context, repo *gitx.Repo, root, promptDir string) ([]string, error) {
	absPromptDir := ""
	if promptDir != "" {
		absPromptDir = gitx.RealPath(promptDir)
	}
	// One Abs for the whole walk, not one per directory: filepath.Abs reads
	// the working directory every call, and the trees under review can hold
	// tens of thousands of them. WalkDir yields root-joined paths, so a
	// cleaned root makes the prefix cut below exact.
	root = filepath.Clean(root)
	absRoot := gitx.RealPath(root)
	abspath := func(path string) string {
		return filepath.Join(absRoot, strings.TrimPrefix(path, root))
	}
	if found, ok := gitProjectPrompts(ctx, repo, root, absPromptDir, abspath); ok {
		return found, nil
	}
	var found []string
	// A cancelled or aborted walk stops early, and what it found so far is a
	// partial review set. Returning it would run a review pass that silently
	// skipped whatever the walk had not reached, so the walk's own error is
	// handed to the caller. A single unreadable subtree is not that case and
	// stays skipped below.
	// The prompt-dir's fold and FileInfo are properties of one directory,
	// computed once for the whole walk rather than per directory in it:
	// sameDir folds and stats both sides, and a large tree asks about every
	// directory it holds. Verbatim hoist of the same values sameDirFolded
	// takes; the per-directory fold of path itself cannot be hoisted, as it
	// is the variable under test.
	foldedPromptDir := ""
	var promptDirInfo fs.FileInfo
	if absPromptDir != "" {
		foldedPromptDir = foldPath(absPromptDir)
		promptDirInfo, _ = os.Stat(absPromptDir)
	}
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable subtree: nothing to discover in it
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			name := d.Name()
			if skipDir(name) || strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			if absPromptDir != "" && sameDirFolded(abspath(path), absPromptDir, foldedPromptDir, promptDirInfo) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), reviewFileSuffix) {
			return nil
		}
		// The DirEntry type alone does not settle it: FIFOs and devices are
		// not prompts, and readNoFollow enforces this again at open time,
		// where it is not racy.
		if !isRegularFile(path) {
			return nil
		}
		found = append(found, path)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	// Collation, not bytes: this order decides which copy of a duplicated
	// project prompt wins in addProjectPrompts, and the discovery comment
	// there promises "the first found in the walk (depth first, directories
	// and files sorted)". A path carrying an accent must not lose to every
	// ASCII path whatever its letters, the same defect fuzzy.Sort exists
	// to fix in the lists a reader sees; here the loser is silent content.
	fuzzy.Sort(found)
	return found, nil
}

// gitProjectPrompts asks git for *-review.md files. ok is false when git
// cannot list the tree, so the caller walks. An empty listing is a successful
// miss: walking would only find ignored or generated-directory files, both
// of which discovery already drops.
func gitProjectPrompts(ctx context.Context, repo *gitx.Repo, root, absPromptDir string, abspath func(string) string) ([]string, bool) {
	rels, err := repo.ListFilesMatching(ctx, "*"+reviewFileSuffix)
	if err != nil {
		return nil, false
	}
	found := make([]string, 0, len(rels))
	sep := string(os.PathSeparator)
	// The prompt-dir's fold and FileInfo are properties of one directory,
	// computed once here rather than per listed file: sameDir folds and stats
	// both sides, and the listing can hold thousands of candidates that all
	// ask about the same directory.
	foldedPromptDir := ""
	var promptDirInfo fs.FileInfo
	if absPromptDir != "" {
		foldedPromptDir = foldPath(absPromptDir)
		promptDirInfo, _ = os.Stat(absPromptDir)
	}
	for _, rel := range rels {
		if skipProjectRel(rel) {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		if absPromptDir != "" {
			// The listing is per file, so a prompt inside promptDir has to
			// be cut on the prefix; the walk cuts the directory instead.
			abs := abspath(path)
			if abs == absPromptDir || strings.HasPrefix(abs, absPromptDir+sep) {
				continue
			}
			// A --prompt-dir that is also a project directory is skipped by the
			// prefix test only when the two spell it the same way. A
			// case-insensitive volume (macOS by default) can spell one
			// directory two ways, so ask the filesystem about the directory
			// holding the file rather than about its text.
			if sameDirFolded(filepath.Dir(abs), absPromptDir, foldedPromptDir, promptDirInfo) {
				continue
			}
		}
		if !isRegularFile(path) {
			continue
		}
		found = append(found, path)
	}
	fuzzy.Sort(found) // collation order; see walkProject's sort
	return found, true
}

// sameDirFolded is the fold-and-stat test both callers share. The string
// compare is the common case and costs nothing. The rest exists for
// case-insensitive volumes (the macOS default), where one directory has as many
// spellings as it has cases and no string form of its path can tell. A fold
// mismatch needs no stat: two spellings of one path on a case-insensitive
// volume always fold equal under foldPath's NFC-lowercase-NFC fold (the same
// fold evidence.foldKey uses), so a name that does not fold equal is a
// different directory. EqualFold on the NFC forms would miss the pair
// lowercasing composes ("T" plus a combining diaeresis versus the composed
// lowercase "ẗ"), so the stat would never run for that spelling of one
// directory and the prompt-dir exclusion would miss. A caller asking about
// the same resolved directory many times (the tree walk, the git listing)
// computes foldedResolved and resolvedInfo once and passes them in; sameDir
// is the one-shot form that computes them itself.
func sameDirFolded(path, resolved, foldedResolved string, resolvedInfo fs.FileInfo) bool {
	if path == resolved {
		return true
	}
	if foldPath(path) != foldedResolved {
		return false
	}
	if resolvedInfo == nil {
		return false
	}
	a, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(a, resolvedInfo)
}

func sameDir(path, resolved string) bool {
	// One-shot form of sameDirFolded: compute the resolved side's fold and
	// FileInfo here, once, rather than leaving the shared test to fold it
	// per call. Behaviour is the shared test's: equal strings, then a fold
	// gate, then a stat of each side. Stat'ing resolved here saves the
	// shared test's nil check nothing on this path, so it stays verbatim.
	return sameDirFolded(path, resolved, foldPath(resolved), statOrNil(resolved))
}

// statOrNil is os.Stat with its error folded to nil: sameDirFolded already
// reads a nil resolvedInfo as "no stat", which is the answer a failed stat
// gave the one-shot form this replaces.
func statOrNil(path string) fs.FileInfo {
	fi, _ := os.Stat(path)
	return fi
}

// skipProjectRel reports whether a repo-relative path sits in a directory
// the walk would have skipped: a generated tree, or any hidden directory.
// The file's own name is not judged; walk skips hidden directories, not
// hidden files.
func skipProjectRel(rel string) bool {
	// Directory segments only, scanned in place without splitting: the
	// file's own name (after the last '/') is not judged. '/' is the
	// separator on the only platforms this tool runs (Linux/macOS) and
	// the spelling git lists; the filepath.ToSlash this replaces was a
	// no-op there.
	rest := rel
	for {
		i := strings.IndexByte(rest, '/')
		if i < 0 {
			return false
		}
		seg := rest[:i]
		if skipDir(seg) || strings.HasPrefix(seg, ".") {
			return true
		}
		rest = rest[i+1:]
	}
}

// sameContent reports whether a project file matches the review it shadows.
//
// The size check settles most pairs without reading anything, and what is
// read is capped at one body plus a sentinel byte (readBounded(path, size+1)
// refuses a file holding that many bytes). The bundled body comes from the
// binary (or --prompt-dir); the project file comes from the reviewed tree,
// and discovery must not buffer an arbitrary file there to decide whether a
// warning is worth printing.
func sameContent(prev Review, path string) bool {
	want, err := prev.Body()
	if err != nil {
		return false
	}
	size, ok := fileSize(path)
	if !ok {
		return false
	}
	// Body strips a UTF-8 BOM (and decodes a UTF-16 BOM), so a file that is
	// the body plus that mark is the same text. A UTF-16 twin is about
	// twice the bytes, plus its BOM: admit sizes a decoding could produce
	// and let the decoded comparison below decide, rather than refusing
	// the twin unread.
	if !(size == int64(len(want)) || size == int64(len(want))+int64(len("\xef\xbb\xbf")) ||
		(size >= 2 && size <= 2*int64(len(want))+2)) {
		return false
	}
	got, ok := readBounded(path, size+1)
	return ok && decodePromptText(string(got)) == want
}

// sameFile reports whether two prompt copies are byte-identical.
//
// Equal sizes are the common case for real duplicates and are required for
// identical content anyway, so differing sizes answer without a read. A pair
// over maxBytes is refused unread: neither copy could ever load as a prompt,
// and reporting them as conflicting keeps two multi-gigabyte files out of
// memory.
func sameFile(a, b string) bool {
	sa, oka := fileSize(a)
	sb, okb := fileSize(b)
	if !oka || !okb || sa != sb || sa > maxBytes {
		return false
	}
	ab, readA := readBounded(a, sa+1)
	bb, readB := readBounded(b, sb+1)
	return readA && readB && int64(len(ab)) == sa && int64(len(bb)) == sb && bytes.Equal(ab, bb)
}

func fileSize(path string) (int64, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < 0 {
		return 0, false
	}
	return fi.Size(), true
}

// readCapped reads r to EOF, at most limit bytes, into an allocation sized
// from hint (the open-time stat) clamped to the limit. hint never decides
// the result: growth past it is still read (up to limit) and the caller
// still refuses a full limit bytes, so a file swapped between the stat and
// the read behaves exactly as the limited ReadAll behaved, minus the
// doubling copies io.ReadAll pays growing from 512B.
func readCapped(r io.Reader, hint, limit int64) ([]byte, error) {
	capHint := min(max(hint, 0), limit)
	buf := make([]byte, 0, capHint)
	for int64(len(buf)) < limit {
		if int64(cap(buf)) == int64(len(buf)) {
			// Growth past the hint (file grew after the stat): double like
			// io.ReadAll, still capped at limit so a hostile file cannot
			// force an allocation past what the caller allowed.
			// Saturate the doubling: len(buf)*2 wraps negative past
			// MaxInt64/2, and the <512 floor would then hand make a tiny
			// cap that the following Read already filled, looping nowhere.
			length := int64(len(buf))
			grow := length * 2
			if length > 0 && grow/length != 2 {
				grow = limit
			}
			if grow < 512 {
				grow = 512
			}
			if grow > limit {
				grow = limit
			}
			bigger := make([]byte, len(buf), grow)
			copy(bigger, buf)
			buf = bigger
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return nil, err
		}
		if n == 0 {
			return buf, nil
		}
	}
	return buf, nil
}

// readBounded reads at most limit bytes of path. ok is false on an error, a
// non-regular file (symlink, FIFO, device), or when the file holds limit
// bytes or more, so a caller that stats size n and passes n+1 can tell a
// full read from truncation. A non-positive limit reads nothing and
// reports false: io.LimitReader with a negative n is an immediate EOF,
// which a caller passing size+1 at MaxInt64 would otherwise read as a
// successful empty read.
func readBounded(path string, limit int64) ([]byte, bool) {
	if limit <= 0 {
		return nil, false
	}
	f, fi, err := safefile.OpenRead(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	got, err := readCapped(f, fi.Size(), limit)
	if err != nil || int64(len(got)) >= limit {
		return nil, false
	}
	return got, true
}

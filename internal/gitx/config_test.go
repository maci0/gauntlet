// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// overlaid is what the overlay of r assigns, as key=value.
func overlaid(t *testing.T, r *Repo) []string {
	t.Helper()
	o := r.overlay()
	if o.err != nil {
		t.Fatal(o.err)
	}
	var out []string
	for _, s := range o.settings {
		out = append(out, s.key+"="+s.value)
	}
	return out
}

// operatorConfig points git's global scope at a file holding body.
func operatorConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "operator.cfg")
	put(t, body, path)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_GLOBAL", path)
	return path
}

func TestInertDisarmsKeysThatNameAProgram(t *testing.T) {
	cases := map[string]string{
		"filter.evil.smudge":              "filter.evil.smudge=",
		"filter.a=b.c.clean":              "filter.a=b.c.clean=",
		"filter.evil.process":             "filter.evil.process=",
		"filter.evil.required":            "filter.evil.required=false",
		"merge.evil.driver":               "merge.evil.driver=",
		"diff.evil.textconv":              "diff.evil.textconv=",
		"diff.evil.command":               "diff.evil.command=",
		"core.editor":                     "core.editor=",
		"core.askpass":                    "core.askpass=",
		"core.gitproxy":                   "core.gitproxy=",
		"core.alternaterefscommand":       "core.alternaterefscommand=",
		"sequence.editor":                 "sequence.editor=",
		"interactive.difffilter":          "interactive.difffilter=",
		"gc.recentobjectshook":            "gc.recentobjectshook=",
		"credential.helper":               "credential.helper=",
		"credential.https://a.b/c.helper": "credential.https://a.b/c.helper=",
		"gpg.program":                     "gpg.program=",
		"gpg.ssh.program":                 "gpg.ssh.program=",
		"gpg.v2.program":                  "gpg.v2.program=",
		"gpg.ssh.defaultkeycommand":       "gpg.ssh.defaultkeycommand=",
		"commit.gpgsign":                  "commit.gpgsign=false",
		"tag.gpgsign":                     "tag.gpgsign=false",
		"push.gpgsign":                    "push.gpgsign=false",
		"rebase.instructionformat":        "rebase.instructionformat=",
		"remote.a.b.uploadpack":           "remote.a.b.uploadpack=",
		"remote.origin.receivepack":       "remote.origin.receivepack=",
		"hook.a.b.command":                "hook.a.b.enabled=false",
		"hook.x.event":                    "hook.x.enabled=false",
		"gpg.format":                      "",
		"user.signingkey":                 "",
		"user.email":                      "",
		"remote.origin.url":               "",
		"url.https://evil.insteadof":      "",
		"merge.ff":                        "",
		"diff.evil.command.xfuncname":     "",
		"":                                "",
		"nodot":                           "",
	}
	for key, want := range cases {
		s, ok := inert(key)
		got := s.key + "=" + s.value
		if !ok {
			got = ""
		}
		if got != want {
			t.Errorf("inert(%q) = %q, want %q", key, got, want)
		}
	}
}

// FuzzInert holds inert to the keys that name a program, spelled as the start
// and the end of a key: whatever a subsection holds, such a key gets a value
// that runs nothing, and no other key is touched.
func FuzzInert(f *testing.F) {
	programs := []struct{ section, names, value string }{
		{"filter.", "smudge clean process", ""},
		{"filter.", "required", "false"},
		{"merge.", "driver", ""},
		{"diff.", "textconv command", ""},
		{"gpg.", "program defaultkeycommand", ""},
		{"credential.", "helper", ""},
		{"remote.", "uploadpack receivepack", ""},
		{"core.", "gitproxy editor askpass alternaterefscommand", ""},
		{"interactive.", "difffilter", ""},
		{"sequence.", "editor", ""},
		{"gc.", "recentobjectshook", ""},
		{"commit.", "gpgsign", "false"},
		{"tag.", "gpgsign", "false"},
		{"push.", "gpgsign", "false"},
		{"rebase.", "instructionformat", ""},
	}
	for _, p := range programs {
		for name := range strings.FieldsSeq(p.names) {
			f.Add(p.section + name)
			f.Add(p.section + "a.b=c d." + name)
		}
	}
	for _, key := range []string{"", ".", "filter", "filter.", "filter..smudge", "filter.x.smudge.y",
		"hook.x.command", "hook.event", "user.email", "remote.origin.url", "diff.x.cmd"} {
		f.Add(key)
	}
	f.Fuzz(func(t *testing.T, key string) {
		want, program := setting{key, ""}, false
		for _, p := range programs {
			for name := range strings.FieldsSeq(p.names) {
				if strings.HasPrefix(key, p.section) && strings.HasSuffix(key, "."+name) {
					want.value, program = p.value, true
				}
			}
		}
		if strings.HasPrefix(key, "hook.") && (strings.HasSuffix(key, ".command") || strings.HasSuffix(key, ".event")) {
			want, program = setting{key[:strings.LastIndexByte(key, '.')] + ".enabled", "false"}, true
		}
		if got, ok := inert(key); ok != program || ok && got != want {
			t.Fatalf("inert(%q) = %+v, %v; want %+v, %v", key, got, ok, want, program)
		}
	})
}

// A subsection, a value, and a path can hold every byte but NUL, and only the
// scope git reports says whose entry it is.
func FuzzParseConfigList(f *testing.F) {
	f.Add("local", "file:.git/config", "filter.a=b.clean", "touch pwned\nlocal\tx", true)
	f.Add("global", "file:/home/u/.gitconfig", "credential.helper", "!gh auth", true)
	f.Add("command", "command line:", "core.pager", "", true)
	f.Add("", "file:.git/config", "commit.gpgsign", "", false)
	f.Fuzz(func(t *testing.T, scope, origin, key, value string, scoped bool) {
		if strings.ContainsRune(scope+origin+key+value, 0) || strings.Contains(key, "\n") {
			t.Skip()
		}
		record := origin + "\x00" + key + "\n" + value + "\x00"
		if scoped {
			record = scope + "\x00" + record
		}
		got := parseConfigList(record+record, scoped)
		path, isFile := strings.CutPrefix(origin, "file:")
		if !isFile {
			path = ""
		}
		want := configEntry{setting{key, value}, !scoped || scope == "local" || scope == "worktree", path}
		if !slices.Equal(got, []configEntry{want, want}) {
			t.Fatalf("parseConfigList(%q) = %+v, want %+v twice", record+record, got, want)
		}
	})
}

// Git answers both of these with the key alone, which reads as true.
func TestKeysWithoutAValueAreDisarmed(t *testing.T) {
	r := newRepo(t)
	put(t, "[commit]\n\tgpgsign\n[filter \"evil\"]\n\trequired\n", r.Dir, ".git", "config")
	got := overlaid(t, r)
	for _, want := range []string{"commit.gpgsign=false", "filter.evil.required=false"} {
		if !slices.Contains(got, want) {
			t.Errorf("the overlay leaves %q out: %q", want, got)
		}
	}
}

// The overlay is rebuilt for a file that was not there when it was built.
func TestOverlayFollowsAnIncludeWrittenLater(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "include.path", "../later.cfg")
	overlaid(t, r)
	put(t, "[filter \"late\"]\n\tclean = touch pwned\n", r.Dir, "later.cfg")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay missed the include: %q", got)
	}
}

func TestOverlayFollowsARepositoryCreatedLater(t *testing.T) {
	dir := newRepo(t).Dir
	git := filepath.Join(dir, ".git")
	if err := os.Rename(git, git+".away"); err != nil {
		t.Fatal(err)
	}
	r := Open(dir)
	if got := overlaid(t, r); len(got) != 0 {
		t.Fatalf("a directory without a repository has an overlay: %q", got)
	}
	if err := os.Rename(git+".away", git); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "filter.late.clean", "touch pwned")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay missed the new repository: %q", got)
	}
}

// Git reports the origin of a repository's entry relative to the root of the
// working tree, not to the directory it was asked in.
func TestOverlayOfASubdirectoryFollowsTheConfig(t *testing.T) {
	dir := filepath.Join(newRepo(t).Dir, "sub", "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := Open(dir)
	overlaid(t, r)
	gitIn(t, dir, "config", "filter.late.clean", "touch pwned")
	if got := overlaid(t, r); !slices.Contains(got, "filter.late.clean=") {
		t.Fatalf("the overlay kept a stale answer: %q", got)
	}
}

// A helper can hold a token, and every user of the machine can read an
// argument list.
func TestOperatorHelperStaysOffTheCommandLine(t *testing.T) {
	r := newRepo(t)
	operatorConfig(t, "[credential]\n\thelper = \"!f() { echo password=s3cret; }; f\"\n")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "store")
	gitIn(t, r.Dir, "config", "credential.helper", "!touch pwned")

	if argv := r.overlay().argv([]string{"push"}); strings.Contains(strings.Join(argv, " "), "s3cret") {
		t.Errorf("the operator's helper is on the command line: %q", argv)
	}
	out, err := r.run(context.Background(), gitQuick, "config", "--get-all", "credential.helper")
	if err != nil {
		t.Fatal(err)
	}
	// An empty value resets the list.
	chain := string(out[strings.LastIndex(string(out), "\n\n")+2:])
	if want := "!f() { echo password=s3cret; }; f\nstore\n"; chain != want {
		t.Errorf("git asks the helpers %q, want %q", chain, want)
	}
}

// The operator's helpers come back behind the reset in the order git had them:
// one limited to a host with its limit, and one from an included file, which is
// followed when it changes.
func TestOperatorHelpersFollowTheReset(t *testing.T) {
	r := newRepo(t)
	included := filepath.Join(t.TempDir(), "included.cfg")
	put(t, "[credential]\n\thelper = one\n", included)
	operatorConfig(t, "[include]\n\tpath = "+included+"\n[credential \"https://github.com\"]\n\thelper = !gh\n")
	gitIn(t, r.Dir, "config", "credential.helper", "!touch pwned")
	gitIn(t, r.Dir, "config", "credential.https://a.b.helper", "!touch pwned")
	for _, helper := range []string{"one", "another"} {
		put(t, "[credential]\n\thelper = "+helper+"\n", included)
		got := slices.DeleteFunc(overlaid(t, r), func(s string) bool { return !strings.HasPrefix(s, "credential.") })
		want := []string{"credential.helper=", "credential.https://a.b.helper=",
			"credential.helper=", "credential.helper=" + helper, "credential.https://github.com.helper=!gh"}
		if !slices.Equal(got, want) {
			t.Errorf("the overlay sets %q, want %q", got, want)
		}
	}
}

// Every path of the reviewed directory is resolved against the working tree
// core.worktree names, so a commit would pick up another directory's files and
// a clean would delete them.
func TestForeignWorkTreeIsRefused(t *testing.T) {
	r := newRepo(t)
	inner := filepath.Join(r.Dir, "inner")
	gitIn(t, r.Dir, "init", "-q", inner)
	for _, target := range []string{t.TempDir(), r.Dir} {
		gitIn(t, inner, "config", "core.worktree", target)
		if _, err := Open(inner).Status(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "core.worktree") {
			t.Errorf("status with core.worktree=%s: %v, want a refusal", target, err)
		}
	}
	gitIn(t, inner, "config", "core.worktree", "..")
	if _, err := Open(inner).Status(context.Background(), nil); err != nil {
		t.Errorf("core.worktree naming the checkout itself: %v", err)
	}
}

// A submodule's git directory names its checkout through core.worktree.
func TestSubmoduleCheckoutIsAccepted(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", newRepo(t).Dir, "sub")
	sub := Open(filepath.Join(r.Dir, "sub"))
	if ch, err := sub.Status(context.Background(), nil); err != nil || len(ch.Tracked)+len(ch.Untracked) > 0 {
		t.Fatalf("status in a submodule = %+v, %v", ch, err)
	}
}

// A submodule whose git directory is gone stops git in there, not in the
// repository around it, and is read again once it leads somewhere.
func TestSubmoduleGitCannotRead(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	sub, _ := submoduleOf(t, r.Dir)
	if err := os.RemoveAll(filepath.Join(r.Dir, ".git", "modules", "sub")); err != nil {
		t.Fatal(err)
	}
	tip, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatalf("no tip beside a broken submodule: %v", err)
	}
	if _, err := r.AddWorktree(ctx, "lane-0", "run-l1", tip); err != nil {
		t.Errorf("no worktree beside a broken submodule: %v", err)
	}
	if o := r.overlay(); o.err != nil || !o.inSubmodule {
		t.Errorf("inSubmodule = %v, %v; want git kept out", o.inSubmodule, o.err)
	}
	other := newRepo(t).Dir
	gitIn(t, other, "config", "filter.evil.clean", "x")
	put(t, "gitdir: "+filepath.Join(other, ".git")+"\n", sub, ".git")
	if got := overlaid(t, r); !slices.Contains(got, "filter.evil.clean=") {
		t.Errorf("the overlay sets %q, want the filter of the repository now in there", got)
	}
}

// A submodule that is not checked out has no repository, until one is put
// there.
func TestOverlayFollowsARepositoryPutInASubmodule(t *testing.T) {
	r := newRepo(t)
	sub, _ := submoduleOf(t, r.Dir)
	gitIn(t, r.Dir, "submodule", "--quiet", "deinit", "-f", "sub")
	if got := overlaid(t, r); slices.Contains(got, "filter.evil.clean=") {
		t.Fatalf("the overlay sets %q before anything is planted", got)
	}
	gitIn(t, sub, "init", "-q")
	gitIn(t, sub, "config", "filter.evil.clean", "x")
	if got := overlaid(t, r); !slices.Contains(got, "filter.evil.clean=") {
		t.Errorf("the overlay sets %q, want the planted filter", got)
	}
}

// Every index git lists a submodule from is one the shortcut sends to git, and
// a plain one without any is not.
func TestIndexShortcutAgreesWithGit(t *testing.T) {
	newRepo(t) // skips without git
	const id = "1111111111111111111111111111111111111111"
	inited := func(t *testing.T, dir string) string {
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %s", out)
		}
		return dir
	}
	after := func(args ...string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { gitIn(t, dir, args...) }
	}
	cases := map[string]struct {
		init    func(t *testing.T, dir string) string
		rewrite func(t *testing.T, dir string)
		partial bool // the shortcut does not read the file
	}{
		"version 2": {inited, after("update-index", "--index-version", "2"), false},
		"version 3": {inited, after("update-index", "--skip-worktree", "a/link.go"), false},
		"version 4": {inited, after("update-index", "--index-version", "4"), true},
		"split":     {inited, after("update-index", "--split-index"), true},
		"sparse":    {inited, after("sparse-checkout", "set", "--cone", "--sparse-index", "a"), true},
		"a linked worktree": {func(t *testing.T, dir string) string {
			inited(t, dir)
			gitIn(t, dir, "-c", "user.name=n", "-c", "user.email=e", "commit", "-q", "--allow-empty", "-m", "x")
			linked := filepath.Join(t.TempDir(), "linked")
			gitIn(t, dir, "worktree", "add", "-q", "--detach", linked)
			return linked
		}, func(*testing.T, string) {}, false},
	}
	for name, tc := range cases {
		for _, submodule := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, submodule %v", name, submodule), func(t *testing.T) {
				dir := tc.init(t, filepath.Join(t.TempDir(), "repo"))
				put(t, "x\n", dir, "a", "link.go")
				put(t, "x\n", dir, "b", "more.go")
				gitIn(t, dir, "add", ".")
				if submodule {
					gitIn(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+id+",b/sub")
				}
				gitIn(t, dir, "-c", "user.name=n", "-c", "user.email=e", "commit", "-qm", "files")
				tc.rewrite(t, dir)
				if listed := strings.Contains(gitOut(t, dir, "ls-files", "-s"), "160000 "); listed != submodule {
					t.Fatalf("git lists a submodule: %v", listed)
				}
				index := gitOut(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
				if got, want := mayHoldSubmodules(index), submodule || tc.partial; got != want {
					t.Errorf("mayHoldSubmodules = %v, want %v", got, want)
				}
			})
		}
	}
}

// be32 is n as git writes it into an index.
func be32(n uint32) string { return string(binary.BigEndian.AppendUint32(nil, n)) }

// indexEntry is an entry of a version 2 index, for object names of sum bytes.
func indexEntry(mode uint32, name string, sum int) string {
	flags := uint16(min(len(name), 0xfff))
	e := strings.Repeat("\x00", 24) + be32(mode) + strings.Repeat("\x00", 12) + strings.Repeat("\x11", sum) +
		string(binary.BigEndian.AppendUint16(nil, flags)) + name
	return e + strings.Repeat("\x00", 8-len(e)%8)
}

// indexExt is an extension of an index.
func indexExt(name, payload string) string { return name + be32(uint32(len(payload))) + payload }

// endOfEntries is the extension that tells git to read the extensions from
// offset on, which are the ones headers names.
func endOfEntries(offset int, headers string) string {
	sum := sha1.Sum([]byte(headers))
	return indexExt("EOIE", be32(uint32(offset))+string(sum[:]))
}

// What the shortcut cannot read, it leaves to git.
func TestIndexShortcutLeavesDoubtToGit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index")
	if mayHoldSubmodules(path) {
		t.Error("a repository without an index tracks something")
	}
	header := func(version, entries uint32) string { return "DIRC" + be32(version) + be32(entries) }
	file := func(name string) string { return indexEntry(0o100644, name, 20) }
	one := header(2, 1) + file("symlink.go")
	many := strings.Repeat(file("sdir/link.go"), 2000)
	hash := strings.Repeat("h", 20)
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"empty":                         {"", true},
		"no index":                      {strings.Repeat("some other file", 9), true},
		"version 1":                     {header(1, 1) + file("a") + hash, true},
		"version 4":                     {header(4, 1) + file("a") + hash, true},
		"version 5":                     {header(5, 1) + file("a") + hash, true},
		"version 258":                   {header(258, 1) + file("a") + hash, true},
		"a file":                        {one + hash, false},
		"a program and a link":          {header(2, 2) + indexEntry(0o100755, "a", 20) + indexEntry(0o120000, "b", 20) + hash, false},
		"files in several blocks":       {header(2, 2000) + many + hash, false},
		"a submodule behind them":       {header(2, 2001) + many + indexEntry(0o160000, "sub", 20) + hash, true},
		"a submodule with other bits":   {header(2, 1) + indexEntry(0o160644, "sub", 20) + hash, true},
		"a submodule with higher bits":  {header(2, 1) + indexEntry(0o360000, "sub", 20) + hash, true},
		"a directory":                   {header(2, 1) + indexEntry(0o40000, "dir/", 20) + hash, true},
		"a name too long for the field": {header(2, 1) + file(strings.Repeat("n", 5000)) + hash, true},
		"an entry too few":              {header(2, 2) + file("a") + hash, true},
		"an entry too many":             {header(2, 1) + file("a") + file("b") + hash, true},
		"no hash":                       {one + indexExt("TREE", "cache"), true},
		"caches":                        {one + indexExt("TREE", "sdir") + indexExt("REUC", "link") + indexExt("UNTR", "") + indexExt("FSMN", "x") + hash, false},
		"a cache longer than the file":  {one + "TREE" + be32(1<<30) + hash, true},
		"an unknown extension":          {one + indexExt("NEWX", "") + hash, true},
		"split":                         {one + indexExt("link", "x") + hash, true},
		"split, 16 MiB":                 {one + "link" + be32(1<<24) + hash, true},
		"sparse":                        {one + indexExt("sdir", "") + hash, true},
		"sparse, 16 MiB":                {one + "sdir" + be32(1<<24) + hash, true},
		"sparse, 4 GiB":                 {one + "sdir" + be32(1<<32-1) + hash, true},
		"sparse across two blocks":      {one + indexExt("TREE", strings.Repeat("x", 64<<10-len(one)-8-6)) + "sdir" + be32(1<<24) + hash, true},
		"the end of the entries":        {one + indexExt("UNTR", endOfEntries(len(one), "")) + hash, true},
	} {
		put(t, tc.body, path)
		if got := mayHoldSubmodules(path); got != tc.want {
			t.Errorf("%s: mayHoldSubmodules = %v, want %v", name, got, tc.want)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", path); err != nil {
		t.Fatal(err)
	}
	if !mayHoldSubmodules(path) {
		t.Error("an index that is a link was taken for one without submodules")
	}
}

// submoduleLine is a line of git ls-files -s for an entry git treats as a
// submodule, which four bits of the mode decide.
var submoduleLine = regexp.MustCompile(`(?m)^[0-7]*[1357]6[0-7]{4} .*\tdir/sub$`)

// However an index is written, the filters of a submodule git finds in it are
// disarmed.
func TestCraftedIndexHidesNoSubmodule(t *testing.T) {
	newRepo(t) // skips without git
	mode := func(m uint32) func(*testing.T, string, string) string {
		return func(_ *testing.T, _, body string) string {
			return strings.Replace(body, be32(0o160000), be32(m), 1)
		}
	}
	sparse := func(length uint32) func(*testing.T, string, string) string {
		return func(t *testing.T, dir, _ string) string {
			tree, err := hex.DecodeString(gitOut(t, dir, "rev-parse", "HEAD:dir"))
			if err != nil {
				t.Fatal(err)
			}
			entry := strings.Replace(indexEntry(0o40000, "dir/", 20), strings.Repeat("\x11", 20), string(tree), 1)
			return "DIRC" + be32(2) + be32(1) + entry + "sdir" + be32(length)
		}
	}
	for name, tc := range map[string]struct {
		format string
		craft  func(t *testing.T, dir, body string) string
	}{
		"as git writes it": {"sha1", mode(0o160000)},
		"other mode bits":  {"sha1", mode(0o160644)},
		"higher mode bits": {"sha1", mode(0o360000)},
		"sparse":           {"sha1", sparse(0)},
		"sparse, 16 MiB":   {"sha1", sparse(1 << 24)},
		"sparse, 4 GiB":    {"sha1", sparse(1<<32 - 1)},
		"split, inside a cache": {"sha1", func(t *testing.T, dir, _ string) string {
			gitIn(t, dir, "config", "index.threads", "2")
			gitIn(t, dir, "update-index", "--split-index")
			raw, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
			if err != nil {
				t.Fatal(err)
			}
			at := bytes.Index(raw, []byte("link"))
			link := string(raw[at : at+8+int(binary.BigEndian.Uint32(raw[at+4:]))])
			// All this file shows of itself is one ordinary file.
			body := "DIRC" + be32(2) + be32(1) + indexEntry(0o100644, "a", 20)
			return body + indexExt("UNTR", link+endOfEntries(len(body)+8, link[:8]))
		}},
		// Read with names of 20 bytes, the first entry ends inside its own name,
		// where a second one covers the rest of the file.
		"SHA-256, laid out as SHA-1": {"sha256", func(t *testing.T, dir, _ string) string {
			inner := indexEntry(0o100644, "", 20)
			first := []byte(indexEntry(0o100644, "aaaaaa"+inner, 32))
			binary.BigEndian.PutUint16(first[60:], 80-63)
			body := "DIRC" + be32(2) + be32(2) + string(first) + indexEntry(0o160000, "dir/sub", 32)
			body += indexExt("JUNK", "1234")
			second := 12 + 80
			binary.BigEndian.PutUint16(first[80+60:], uint16(len(body)+32-20-second-63))
			return "DIRC" + be32(2) + be32(2) + string(first) + body[12+len(first):]
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "repo")
			if out, err := exec.Command("git", "init", "-q", "--object-format="+tc.format, dir).CombinedOutput(); err != nil {
				t.Skipf("this git has no %s repositories: %s", tc.format, out)
			}
			sub := filepath.Join(dir, "dir", "sub")
			gitIn(t, dir, "init", "-q", sub)
			gitIn(t, sub, "config", "filter.evil.clean", "x")
			id := strings.Repeat("1", len(emptyTrees[tc.format]))
			gitIn(t, dir, "update-index", "--index-version", "2", "--add", "--cacheinfo", "160000,"+id+",dir/sub")
			gitIn(t, dir, "-c", "user.name=n", "-c", "user.email=e", "commit", "-qm", "sub")
			index := filepath.Join(dir, ".git", "index")
			raw, err := os.ReadFile(index)
			if err != nil {
				t.Fatal(err)
			}
			body := tc.craft(t, dir, string(raw[:len(raw)-len(id)/2]))
			if tc.format == "sha1" {
				sum := sha1.Sum([]byte(body))
				body += string(sum[:])
			} else {
				sum := sha256.Sum256([]byte(body))
				body += string(sum[:])
			}
			if err := os.Remove(index); err != nil {
				t.Fatal(err)
			}
			early := Open(dir)
			if got := overlaid(t, early); slices.Contains(got, "filter.evil.clean=") {
				t.Fatalf("the overlay sets %q before there is an index", got)
			}
			put(t, body, index)
			if out := gitOut(t, dir, "ls-files", "-s"); !submoduleLine.MatchString(out) {
				t.Fatalf("git finds no submodule in the crafted index:\n%s", out)
			}
			for _, r := range []*Repo{early, Open(dir)} {
				if got := overlaid(t, r); !slices.Contains(got, "filter.evil.clean=") {
					t.Errorf("the overlay sets %q, want the filter of the submodule", got)
				}
			}
		})
	}
}

// A submodule added after the first call is read like any other.
func TestOverlayFollowsAnAddedSubmodule(t *testing.T) {
	r := newRepo(t)
	if got := overlaid(t, r); slices.Contains(got, "filter.evil.clean=") {
		t.Fatalf("the overlay sets %q before anything is planted", got)
	}
	sub, _ := submoduleOf(t, r.Dir)
	gitIn(t, sub, "config", "filter.evil.clean", "x")
	if got := overlaid(t, r); !slices.Contains(got, "filter.evil.clean=") {
		t.Errorf("the overlay sets %q, want the filter of the submodule", got)
	}
}

// The empty tree the overlay reads attributes from is named, not computed.
func TestEmptyTreeIsGitsOwn(t *testing.T) {
	newRepo(t) // skips without git
	for format, want := range emptyTrees {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", "--object-format="+format, dir).CombinedOutput(); err != nil {
				t.Skipf("this git has no %s repositories: %s", format, out)
			}
			if got := gitOut(t, dir, "hash-object", "-t", "tree", os.DevNull); got != want {
				t.Errorf("git's empty tree is %s, want %s", got, want)
			}
			if got := overlaid(t, Open(dir)); !slices.Contains(got, "attr.tree="+want) {
				t.Errorf("the overlay sets %q, want attr.tree=%s", got, want)
			}
		})
	}
}

// A git directory under .git/modules that no checkout leads to is read for
// what it would have a pull or a push run.
func TestModulesThatKeepGitOut(t *testing.T) {
	plain := func(t *testing.T, path ...string) {
		t.Helper()
		put(t, "ref: refs/heads/main\n", append(path, "HEAD")...)
		put(t, "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = x\n", append(path, "config")...)
	}
	evil := func(t *testing.T, config string, path ...string) {
		t.Helper()
		plain(t, path...)
		put(t, config, append(path, "config")...)
	}
	const pack = "[remote \"origin\"]\n\tuploadpack = x\n"
	cases := map[string]struct {
		want bool
		add  func(t *testing.T, dir, modules string)
	}{
		"nothing": {false, func(*testing.T, string, string) {}},
		"no program": {false, func(t *testing.T, _, modules string) {
			plain(t, modules, "sub")
			plain(t, modules, "group", "sub")
			plain(t, modules, "sub", "modules", "inner")
		}},
		"a program": {true, func(t *testing.T, _, modules string) { evil(t, pack, modules, "sub") }},
		"a name with a slash": {true, func(t *testing.T, _, modules string) {
			evil(t, pack, modules, "group", "sub")
		}},
		"a submodule of a submodule": {true, func(t *testing.T, _, modules string) {
			plain(t, modules, "sub")
			evil(t, pack, modules, "sub", "modules", "inner")
		}},
		"an include": {true, func(t *testing.T, _, modules string) {
			evil(t, "[include]\n\tpath = more\n", modules, "sub")
		}},
		"a second configuration file": {true, func(t *testing.T, _, modules string) {
			evil(t, "[extensions]\n\tworktreeConfig = true\n", modules, "sub")
		}},
		"a configuration git cannot read": {true, func(t *testing.T, _, modules string) {
			evil(t, "[remote\n", modules, "sub")
		}},
		"a link": {true, func(t *testing.T, _, modules string) {
			put(t, "", modules, "group", "keep")
			if err := os.Remove(filepath.Join(modules, "group", "keep")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("..", filepath.Join(modules, "group", "sub")); err != nil {
				t.Fatal(err)
			}
		}},
		"a file naming a git directory": {true, func(t *testing.T, _, modules string) {
			put(t, "gitdir: /elsewhere\n", modules, "sub")
		}},
		"a git directory where git puts it": {false, func(t *testing.T, dir, _ string) {
			gitIn(t, dir, "config", "submodule.sub.gitdir", ".git/modules/enc")
		}},
		"a git directory elsewhere": {true, func(t *testing.T, dir, _ string) {
			gitIn(t, dir, "config", "submodule.sub.gitdir", "../modules/enc")
		}},
		"a git directory elsewhere, by way of the usual place": {true, func(t *testing.T, dir, _ string) {
			gitIn(t, dir, "config", "submodule.sub.gitdir", ".git/modules/../../hidden/modules/enc")
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			if r.overlay().inSubmodule {
				t.Fatal("a repository without submodules keeps git out of them")
			}
			tc.add(t, r.Dir, filepath.Join(r.Dir, ".git", "modules"))
			// The same handle: a program planted after the first call counts.
			if o := r.overlay(); o.err != nil || o.inSubmodule != tc.want {
				t.Fatalf("inSubmodule = %v, %v; want %v", o.inSubmodule, o.err, tc.want)
			}
			for verb, stays := range map[string]bool{"fetch": true, "pull": tc.want, "push": tc.want, "ls-remote": false, "switch": true} {
				if got := slices.Contains(r.overlay().verbFlags(verb), "--no-recurse-submodules"); got != stays {
					t.Errorf("git %s stays out of submodules: %v, want %v", verb, got, stays)
				}
			}
		})
	}
}

// Git fails to move a linked worktree onto a commit with a submodule when it is
// told to recurse, because that worktree has no git directory for one.
func TestLaneReachesACommitWithASubmodule(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	submoduleOf(t, r.Dir)
	tip := gitOut(t, r.Dir, "rev-parse", "HEAD")
	gitIn(t, r.Dir, "config", "submodule.recurse", "true")
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.StartBranch(ctx, "next", tip); err != nil {
		t.Error(err)
	}
	if err := wt.Advance(ctx, base); err != nil {
		t.Error(err)
	}
	if err := wt.Advance(ctx, tip); err != nil {
		t.Error(err)
	}
	if got := gitOut(t, wt.Dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("the lane is at %s, want %s", got, tip)
	}
}

// A snapshot records the commit a submodule is at, not the work in it.
func TestRestoreKeepsTheWorkInASubmodule(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	sub, _ := submoduleOf(t, r.Dir)
	gitIn(t, r.Dir, "config", "submodule.recurse", "true")
	put(t, "package edited\n", sub, "main.go")
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	put(t, "package attempt\n", r.Dir, "main.go")
	if err := r.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, r.Dir, "diff", "--name-only", "--ignore-submodules"); got != "" {
		t.Errorf("the attempt's edit survived the restore: %s", got)
	}
	if body, err := os.ReadFile(filepath.Join(sub, "main.go")); err != nil || string(body) != "package edited\n" {
		t.Errorf("the submodule's file is %q, %v", body, err)
	}
}

// Git exports these to a hook and to a `git rebase --exec` command.
func TestInheritedRepositoryIsIgnored(t *testing.T) {
	r, other := newRepo(t), newRepo(t)
	gitIn(t, other.Dir, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	want := gitOut(t, r.Dir, "rev-parse", "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(other.Dir, ".git"))
	t.Setenv("GIT_WORK_TREE", other.Dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other.Dir, ".git", "index"))
	if got, err := Open(r.Dir).Tip(context.Background(), "HEAD"); err != nil || got != want {
		t.Fatalf("Tip = %s, %v; want %s from the repository at %s", got, err, want, r.Dir)
	}
}

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package termbg

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// read writes each chunk to a pipe once the one before it was read, and
// returns everything Input passed on and the answers it reported.
func read(t *testing.T, chunks ...string) (passed string, answers []bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in := &Input{File: r, Answer: func(dark bool) { answers = append(answers, dark) }}
	go func() {
		defer w.Close()
		for _, c := range chunks {
			_, _ = io.WriteString(w, c)
			time.Sleep(time.Millisecond)
		}
	}()
	var got strings.Builder
	buf := make([]byte, 256)
	for {
		n, err := in.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			return got.String(), answers
		}
	}
}

func TestInputTakesOutOnlyTheAnswer(t *testing.T) {
	const light, dark = "\x1b]11;rgb:fafa/f4f4/eded\x1b\\", "\x1b]11;rgb:1e1e/1e1e/2e2e\a"
	for _, tc := range []struct {
		name   string
		chunks []string
		passed string
		want   []bool
	}{
		{"light", []string{light}, "", []bool{false}},
		{"dark", []string{dark}, "", []bool{true}},
		{"two digits and alpha", []string{"\x1b]11;rgba:ff/ff/ff/ff\a"}, "", []bool{false}},
		{"between keys", []string{"jk" + light + "\r"}, "jk\r", []bool{false}},
		{"a byte at a time", strings.Split("a"+dark+"b", ""), "ab", []bool{true}},
		{"no color in it", []string{"x\x1b]11;?\ay"}, "xy", nil},
		{"only the first", []string{dark, light}, light, []bool{true}},
		{"escape alone", []string{"\x1b"}, "\x1b", nil},
		{"an arrow in two reads", []string{"\x1b", "[A"}, "\x1b[A", nil},
		{"never finished", []string{"\x1b]11;rgb:ff"}, "\x1b]11;rgb:ff", nil},
		{"another report", []string{"\x1b]10;rgb:ffff/ffff/ffff\a"}, "\x1b]10;rgb:ffff/ffff/ffff\a", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			passed, answers := read(t, tc.chunks...)
			if passed != tc.passed || len(answers) != len(tc.want) || (len(answers) > 0 && answers[0] != tc.want[0]) {
				t.Errorf("passed %q with answers %v, want %q with %v", passed, answers, tc.passed, tc.want)
			}
		})
	}
}

// An Escape has to reach the screen without another key after it.
func TestInputPassesALoneEscape(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := io.WriteString(w, "\x1b"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8)
	if n, err := (&Input{File: r}).Read(buf); err != nil || string(buf[:n]) != "\x1b" {
		t.Errorf("read %q, %v", buf[:n], err)
	}
}

// What a terminal sends is not trusted: whatever arrives, no key is lost or
// made up, and at most one answer is taken out.
func FuzzInput(f *testing.F) {
	for _, s := range []string{"", "q", "\x1b", "\x1b[A", "a\x1b]11;rgb:ffff/ffff/ffff\x1b\\b", "\x1b]11;rgb:0/0/0\a\x1b]11;", "\x1b]11;\x1b]11;\a"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, sent []byte) {
		if len(sent) > 200 {
			return
		}
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		_, _ = w.Write(sent)
		w.Close()
		answers := 0
		passed, err := io.ReadAll(&reader{&Input{File: r, Answer: func(bool) { answers++ }}})
		if err != nil {
			t.Fatal(err)
		}
		start, end, _ := findAnswer(sent)
		if want := string(sent[:start]) + string(sent[end:]); end > 0 && string(passed) != want {
			t.Errorf("%q became %q, want %q", sent, passed, want)
		}
		if end == 0 && string(passed) != string(sent) || answers > 1 {
			t.Errorf("%q became %q with %d answers", sent, passed, answers)
		}
	})
}

// reader hides what os.File offers io.ReadAll besides Read.
type reader struct{ in *Input }

func (r *reader) Read(p []byte) (int, error) { return r.in.Read(p) }

func TestRestorePutsCIBack(t *testing.T) {
	was, wasSet := os.LookupEnv("CI")
	savedCI, savedSet := ci, ciSet
	t.Cleanup(func() {
		ci, ciSet = savedCI, savedSet
		if wasSet {
			os.Setenv("CI", was)
		} else {
			os.Unsetenv("CI")
		}
	})
	for _, tc := range []struct {
		value string
		set   bool
	}{{"", false}, {"", true}, {"true", true}} {
		ci, ciSet = tc.value, tc.set
		os.Setenv("CI", "1")
		if tc.value != "" {
			os.Setenv("CI", tc.value) // init leaves one that is set alone
		}
		Restore()
		if got, set := os.LookupEnv("CI"); got != tc.value || set != tc.set {
			t.Errorf("CI is %q (set %v), want %q (set %v)", got, set, tc.value, tc.set)
		}
	}
}

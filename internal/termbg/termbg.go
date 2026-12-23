// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package termbg learns whether the terminal is light or dark without making
// a command wait for the answer.
//
// Bubble Tea asks the terminal while its package initializes, so every command
// asked, waited up to five seconds on a terminal that does not answer (docker
// run -t, ssh -tt from a script), and dropped what was typed meanwhile. The
// question is skipped while CI is set, so this package sets it before Bubble
// Tea initializes and Restore puts it back.
//
// Of the packages whose imports have all been initialized, Go initializes the
// one with the first path. Bubble Tea waits for termenv. This path sorts
// before termenv's, so this package runs first as long as it imports only what
// termenv imports too. TestCommandsAskTheTerminalNothing holds the outcome.
package termbg

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var ci, ciSet = os.LookupEnv("CI")

func init() {
	if ci == "" {
		os.Setenv("CI", "1")
	}
}

// Restore puts CI back as the process was given it. The importer of Bubble Tea
// calls it from its own init, before anything reads the environment.
func Restore() {
	switch {
	case ci != "":
	case ciSet:
		os.Setenv("CI", "")
	default:
		os.Unsetenv("CI")
	}
}

// Question asks the terminal for its background color.
const Question = "\x1b]11;?\x1b\\"

const answerPrefix = "\x1b]11;"

// splitWait is how long the rest of an answer may take once its first byte
// was read. An Escape typed before the answer is held back this long.
const splitWait = 25_000 // microseconds

// Input is a terminal whose answer to Question is taken out of what is read
// from it. Everything else, typed before the answer or after it, stays.
type Input struct {
	*os.File
	// Answer is called once, from Read, if the terminal answers.
	Answer   func(dark bool)
	answered bool
}

func (in *Input) Read(p []byte) (int, error) {
	n, err := in.File.Read(p)
	for err == nil && !in.answered {
		start, end, partial := findAnswer(p[:n])
		if end > 0 {
			spec := string(p[start+len(answerPrefix) : end])
			n = start + copy(p[start:], p[end:n])
			in.answered = true
			if dark, ok := parseDark(spec); ok {
				in.Answer(dark)
			}
			break
		}
		if !partial || n == len(p) || !in.ready() {
			break
		}
		var more int
		more, err = in.File.Read(p[n:])
		n += more
	}
	if n > 0 {
		err = nil // the next Read reports it
	}
	return n, err
}

func (in *Input) ready() bool {
	fd := int(in.Fd())
	var fds unix.FdSet
	fds.Set(fd)
	n, err := unix.Select(fd+1, &fds, nil, nil, &unix.Timeval{Usec: splitWait})
	return err == nil && n > 0
}

// findAnswer locates an answer in b. end is 0 without a whole one, and partial
// says that b ends inside what may be one.
func findAnswer(b []byte) (start, end int, partial bool) {
	start = bytes.Index(b, []byte(answerPrefix))
	if start < 0 {
		for n := len(answerPrefix) - 1; n > 0; n-- {
			if bytes.HasSuffix(b, []byte(answerPrefix[:n])) {
				return 0, 0, true
			}
		}
		return 0, 0, false
	}
	for i := start + len(answerPrefix); i < len(b); i++ {
		switch {
		case b[i] == '\a':
			return start, i + 1, false
		case b[i] == '\\' && b[i-1] == '\x1b':
			return start, i + 1, false
		}
	}
	return start, 0, true
}

// parseDark reads the color of an answer, rgb:RRRR/GGGG/BBBB with one to four
// hex digits a channel, and reports whether it is nearer to black than white.
func parseDark(spec string) (dark, ok bool) {
	_, channels, _ := strings.Cut(strings.TrimRight(spec, "\a\x1b\\"), ":")
	rgb := strings.Split(channels, "/")
	if len(rgb) < 3 {
		return false, false
	}
	lo, hi := 1.0, 0.0
	for _, c := range rgb[:3] {
		v, err := strconv.ParseUint(c, 16, 16)
		if err != nil {
			return false, false
		}
		f := float64(v) / float64(uint64(1)<<(4*len(c))-1)
		lo, hi = min(lo, f), max(hi, f)
	}
	return lo+hi < 1, true
}

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command sbom writes the CycloneDX inventory of the modules linked into
// the binaries it is given, so every release ships one a scanner can read.
//
//	sbom -version 1.2.3 -o dist/sbom.json dist/gauntlet_1.2.3_linux_amd64 ...
//
// The modules come from each binary's own build info, not from the current
// module graph, so the document describes what shipped.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/sbom"
)

// Exit codes, as docs/CLI.md states them for the CLI.
const (
	exitFail  = 1
	exitUsage = 2
)

func main() {
	// As in the CLI: a closed stdout reports EPIPE (exit 1, named on stderr)
	// instead of dying 141 with nothing said.
	signal.Ignore(syscall.SIGPIPE)
	err := run(os.Args[1:])
	var refused usageError
	switch {
	case err == nil:
	case errors.As(err, &refused):
		fmt.Fprintln(os.Stderr, "sbom:", refused.err)
		fmt.Fprint(os.Stderr, refused.usage)
		os.Exit(exitUsage)
	default:
		fmt.Fprintln(os.Stderr, "sbom:", err)
		os.Exit(exitFail)
	}
}

// usageError is a mistake in the invocation, exit 2 instead of 1, so a make
// recipe can tell a typo from a failed inventory. It carries the usage
// screen.
type usageError struct {
	err   error
	usage string
}

func (u usageError) Error() string { return u.err.Error() }
func (u usageError) Unwrap() error { return u.err }

func run(args []string) error {
	fs := flag.NewFlagSet("sbom", flag.ContinueOnError)
	out := fs.String("o", "", "write the document here")
	version := fs.String("version", "", "released version, recorded as the subject's version")
	// The flag package would print help and errors to one stream. Discarded
	// here: help goes to stdout with exit 0, an error and its usage to
	// stderr.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if _, werr := fmt.Fprint(os.Stdout, usageText(fs)); werr != nil {
				return fmt.Errorf("cannot write the usage screen: %w", werr)
			}
			return nil
		}
		return usageError{err, usageText(fs)}
	}
	binaries := fs.Args()
	switch {
	case *out == "":
		return refuse(fs, errors.New("no output path; pass -o FILE"))
	case *version == "":
		return refuse(fs, errors.New("no release version; pass -version VERSION"))
	case len(binaries) == 0:
		return refuse(fs, errors.New("no binaries; pass the built paths to inventory"))
	}

	perBinary := make([][]sbom.Module, 0, len(binaries))
	name, modulePath := "", ""
	for _, path := range binaries {
		mainPath, mods, err := sbom.FromBinary(path)
		if err != nil {
			return err
		}
		perBinary = append(perBinary, mods)
		if name == "" {
			name, modulePath = filepath.Base(mainPath), mainPath
		} else if mainPath != modulePath {
			return fmt.Errorf("%s is built from %s, not %s; one release is one program", path, mainPath, modulePath)
		}
	}

	mods, err := sbom.Merge(perBinary)
	if err != nil {
		return err
	}
	licensed, err := sbom.ResolveLicenses(mods)
	if err != nil {
		return err
	}
	if err := checkInventory(licensed); err != nil {
		return err
	}
	doc := sbom.New(name, modulePath, *version, licensed)
	outDir := filepath.Dir(*out)
	outAbs, err := filepath.Abs(*out)
	if err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	if err := gauntlethome.WriteStreamAtomic(outDir, "."+filepath.Base(*out)+"-", outAbs, 0o644, doc.Write); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	fmt.Fprintf(os.Stderr, "sbom: %s lists %d modules\n", *out, len(doc.Components))
	return nil
}

// usageLead is what the flag package's own defaults cannot carry.
const usageLead = `usage: sbom -o FILE -version VERSION BINARY [BINARY...]

Write the CycloneDX inventory of the modules linked into each binary, read
from the binary's own build info rather than the module graph.

example: sbom -o dist/sbom.json -version 1.2.3 dist/gauntlet_1.2.3_linux_amd64

flags:
`

// usageText renders the usage screen, its flag list from the registered
// flags.
func usageText(fs *flag.FlagSet) string {
	var buf bytes.Buffer
	fmt.Fprint(&buf, usageLead)
	fs.SetOutput(&buf)
	fs.PrintDefaults()
	return buf.String()
}

// refuse returns the usage error main exits 2 for.
func refuse(fs *flag.FlagSet, err error) error {
	return usageError{err, usageText(fs)}
}

// checkInventory fails when a module carries no resolved license or no
// go.sum hash, naming every one of them. It runs before the document is
// written, so no release ships an inventory that is silent about the terms
// of a module or gives a scanner nothing to check it against, which is the
// case for a module reached through a directory replace.
func checkInventory(mods []sbom.Module) error {
	// A binary built with no third-party module would pass the loops below
	// over nothing.
	if len(mods) == 0 {
		return errors.New("no modules to inventory: the binaries link nothing, so the document would name no dependency")
	}
	var unlicensed, unhashed []string
	for _, m := range mods {
		if m.License == "" {
			unlicensed = append(unlicensed, m.Path+" "+m.Version)
		}
		if m.Sum == "" {
			unhashed = append(unhashed, m.Path+" "+m.Version)
		}
	}
	var problems []string
	if len(unlicensed) > 0 {
		problems = append(problems, fmt.Sprintf("no license resolved for %d of %d modules: %s",
			len(unlicensed), len(mods), strings.Join(unlicensed, ", ")))
	}
	if len(unhashed) > 0 {
		problems = append(problems, fmt.Sprintf("no go.sum hash recorded for %d of %d modules: %s",
			len(unhashed), len(mods), strings.Join(unhashed, ", ")))
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"strings"
	"testing"
)

// foldName composes after the lowercase, as evidence.foldKey does.
// "T" plus a combining diaeresis lowercases to "t" plus that mark, while
// the composed lowercase "ẗ" (U+1E97) stays one rune, so folding with NFC
// first alone keyed the two spellings of one name apart.
func TestFoldNameComposesAfterLowercase(t *testing.T) {
	decomposed := "T\u0308-agent"
	composed := "\u1e97-agent"
	if foldName(decomposed) != foldName(composed) {
		t.Errorf("foldName(%q) = %q, foldName(%q) = %q; one name stored as two keys",
			decomposed, foldName(decomposed), composed, foldName(composed))
	}
}

// An agent name is keyed on foldName at every site that stores one or looks one
// up, and isBuiltinTool is one of those sites. It compared with EqualFold,
// whose SimpleFold orbits equate runes the name key keeps apart: the long s
// (U+017F) folds to "s" there and stays itself in foldName. So
// "cur\u017For-agent" passed validation as a built-in while CustomDef, the flag
// tables, and BuildCmd all missed it, and the name failed at launch instead of
// being refused where it was typed -- and the same spelling could not be
// defined either, because Register read it as a redefinition of the built-in.
func TestBuiltinNamesKeyOnTheNameFold(t *testing.T) {
	t.Cleanup(resetCustom(t))
	longS := "cur\u017For-agent"
	if !strings.EqualFold("cursor-agent", longS) {
		t.Fatalf("fixture %q is not EqualFold-equal to cursor-agent, so it proves nothing", longS)
	}
	if foldName(longS) == "cursor-agent" {
		t.Fatalf("foldName equates %q with cursor-agent, so the fixture proves nothing", longS)
	}
	if isBuiltinTool(longS) {
		t.Errorf("%q is not a built-in: the name key keeps it apart from cursor-agent", longS)
	}
	if _, err := ParseSpecs(longS); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("ParseSpecs(%q) = %v, want the unknown-tool error at flag parsing", longS, err)
	}
	def := Custom{Argv: []string{"long-s", "{prompt}"}}
	if err := Register(longS, def); err != nil {
		t.Fatalf("Register(%q): %v", longS, err)
	}
	if _, ok := CustomDef(longS); !ok {
		t.Errorf("%q was registered but its own spelling does not find it", longS)
	}
	// A built-in under another case is still a redefinition of it: the fold
	// this check makes is case folding, not a spelling of its own.
	if err := Register("CURSOR-AGENT", def); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Errorf("Register(CURSOR-AGENT) = %v, want the built-in refusal", err)
	}
}

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// Keys in one agents.json that differ only by normalization form are one
// identity: Register stores NFC, so two spellings would install the first
// and refuse the second mid-load, leaving a half-loaded registry. The
// case-fold clash check catches this pair before any store.
func TestLoadCustomFileRefusesNormalizationDuplicateKeys(t *testing.T) {
	t.Cleanup(resetCustom(t))
	dir := t.TempDir()
	path := filepath.Join(dir, "agents.json")
	nfc := "café-agent"
	nfd := norm.NFD.String(nfc)
	if nfd == nfc {
		t.Fatal("test fixture is not decomposed")
	}
	body := `{"` + nfc + `":{"argv":["nfc-bin","{prompt}"]},"` + nfd + `":{"argv":["nfd-bin","{prompt}"]}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	err := LoadCustomFile(path)
	if err == nil {
		t.Fatal("normalization-duplicate keys loaded without an error")
	}
	if _, ok := CustomDef(nfc); ok {
		t.Error("first spelling registered despite the refused load: half-loaded registry")
	}
	if _, ok := CustomDef(nfd); ok {
		t.Error("second spelling registered despite the refused load")
	}
	// The refusal names the duplicated key (the duplicate-key scan is
	// NFC-aware, so the pair fails there, before any registration).
	if !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error %q does not name the duplicate identity", err)
	}
}

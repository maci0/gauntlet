// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// FuzzLoadCustomFileAtomic drives the file loader LoadCustomFile runs at
// startup over arbitrary agents.json bytes. FuzzCustomDefinitions pins the
// strict decoder beneath it; this pins what the loader does with a file that
// decodes: acceptance is all-or-nothing. A rejected file changes no registry
// entry, including the case-fold clash Register refuses only at store time
// ("Alpha" and "alpha" in one file), because the loader documents that it
// validates the complete file before changing the registry.
func FuzzLoadCustomFileAtomic(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{}`),
		[]byte(`{"Alpha":{"argv":["x","{prompt}"]},"alpha":{"argv":["y","{prompt}"]}}`),
		[]byte(`{"valid":{"argv":["valid","{prompt}"]},"invalid":{"argv":[]}}`),
		[]byte(`{"claude":{"argv":["x","{prompt}"]}}`),
		[]byte(`{"piclone":{"argv":["piclone","-p","{prompt}"]}}`),
		[]byte(`null`),
		[]byte(`{not json`),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		t.Cleanup(resetCustom(t))
		dir := t.TempDir()
		path := filepath.Join(dir, "agents.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		before := CustomNames()
		err := LoadCustomFile(path)
		after := CustomNames()
		if err != nil {
			if !slices.Equal(before, after) {
				t.Fatalf("rejected file %q changed the registry: %v -> %v (err %v)", data, before, after, err)
			}
			return
		}
		// An accepted file registers exactly the names it declared, each
		// findable under its own spelling.
		defs, present, derr := decodeDefinitionsFile[Custom](path)
		if derr != nil || !present {
			t.Fatalf("accepted file %q does not re-decode: present=%v err=%v", data, present, derr)
		}
		for name := range defs {
			def, ok := CustomDef(name)
			if !ok {
				t.Fatalf("accepted file %q did not register %q", data, name)
			}
			if !reflect.DeepEqual(def, defs[name]) {
				t.Fatalf("registered %q differs from file: %+v vs %+v", name, def, defs[name])
			}
		}
	})
}

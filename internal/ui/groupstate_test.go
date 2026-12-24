// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"
)

// A group header's expanded state is drawn as a triangle, which a screen
// reader announces as a glyph with no meaning (SC 1.4.1, 4.1.2). The row
// names the state in words beside the group name, so the state is readable
// from the row itself rather than only from the hint line once the cursor
// arrives.
func TestPickerGroupHeaderNamesItsState(t *testing.T) {
	p := demoPicker()
	p.w, p.h = 110, 40
	p.open[0] = false
	view := stripANSI(p.View())
	if !strings.Contains(view, "(collapsed)") {
		t.Fatalf("a collapsed group header does not say so:\n%s", view)
	}
	p.open[0] = true
	view = stripANSI(p.View())
	if !strings.Contains(view, "(expanded)") {
		t.Fatalf("an expanded group header does not say so:\n%s", view)
	}
	// A filter holds every set open without setting open, so the header says
	// expanded there too: the row the reader sees is open, and a header calling
	// it collapsed while its reviews stand under it names a state they are not in.
	p.open[0] = false
	p.filter = "sec"
	view = stripANSI(p.View())
	if !strings.Contains(view, "(expanded)") || strings.Contains(view, "(collapsed)") {
		t.Fatalf("a filtered group header does not match the open rows under it:\n%s", view)
	}
}

// How many of a set's reviews are picked is the row's value. A long set name
// at 80 columns took the count off the screen together with its meter.
func TestPickerGroupHeaderKeepsItsCount(t *testing.T) {
	const name = "perceived-performance"
	for _, w := range []int{100, 80, 50} {
		p := newPicker(PickConfig{Groups: []PickGroup{{Name: name, Reviews: []PickReview{
			{Name: "a-review"}, {Name: "b-review"}}}}})
		p.w, p.h, p.ready = w, 24, true
		p.selected["a-review"] = true
		var row string
		for l := range strings.SplitSeq(stripANSI(p.View()), "\n") {
			if strings.Contains(l, "▸ ") {
				row = l
			}
		}
		if !strings.Contains(row, "1/2") || !strings.Contains(row, name[:9]) {
			t.Errorf("at %d columns the set row is %q, want its name and 1/2", w, row)
		}
	}
}

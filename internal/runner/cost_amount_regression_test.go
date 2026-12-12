// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "testing"

// A decimal USD amount is defined by its value, not by how many leading
// zeros it spells: "00000000001" is one dollar, and the nine-fractional-digit
// cap already bounds the value parseCostAmount can return. Refusing it on
// byte length rejects a documented input form.
func TestParseCostAmountLeadingZeros(t *testing.T) {
	if n, ok := parseCostAmount("00000000001"); !ok || n != 1_000_000_000 {
		t.Fatalf("parseCostAmount(00000000001) = %d, %v; want 1000000000, true", n, ok)
	}
	if _, ok := parseCostRate("flat:00000000001"); !ok {
		t.Fatal("flat rate with leading zeros refused")
	}
	// The value bound still holds: one past the largest nanodollar total
	// is refused however it is spelled.
	if _, ok := parseCostRate("flat:9223372036.854775808"); ok {
		t.Fatal("overflow amount accepted")
	}
	if _, ok := parseCostRate("flat:0009223372036.854775808"); ok {
		t.Fatal("overflow amount with leading zeros accepted")
	}
}

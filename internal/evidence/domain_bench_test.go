// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"strings"
	"testing"
)

// BenchmarkDomainSignals measures one file head through the domain scan the
// suggester pays per source file. The head is probed once before the timer:
// a scan that marked nothing would time its entry checks and report them as
// the cost of the walk, so the probe fails unless the seeded code lands
// both marks the path exists to set.
func BenchmarkDomainSignals(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("package order\n\ntype OrderAggregateRoot struct { Status int }\n\n")
	for range 40 {
		sb.WriteString("func (o *Order) ApprovePayment(amount Money) error {\n")
		sb.WriteString("\tif o.Status == Rejected { return ErrInvalid }\n")
		sb.WriteString("\tif amount.IsNegative() { return errors.New(\"negative money\") }\n")
		sb.WriteString("\to.balance = o.balance.Subtract(amount)\n\treturn nil\n}\n\n")
	}
	head := []byte(sb.String())
	probe := freshSignals()
	domainSignals(&probe, "domain/order.go", head)
	for _, key := range []string{"ddd_model", "ddd_behavior"} {
		if probe.mark[key] == 0 {
			b.Fatalf("seeded head set no %s mark: the timed scan never reaches its walk", key)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	// Each iteration's marks are checked, not just the probe's: a scan that
	// stopped marking between probe and loop would otherwise be timed as
	// the empty path it leaves, and a result read only here keeps the
	// compiler from deleting the timed call as dead work.
	for i := 0; i < b.N; i++ {
		s := freshSignals()
		domainSignals(&s, "domain/order.go", head)
		if s.mark["ddd_model"] == 0 || s.mark["ddd_behavior"] == 0 {
			b.Fatalf("iteration %d set no ddd mark: timed scan never reaches its walk", i)
		}
	}
}

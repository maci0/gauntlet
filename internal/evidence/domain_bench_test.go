// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"strings"
	"testing"
)

// domainBenchHead builds one production-sized head: peekBytes bytes, the
// bound peek reads in suggest.go, holding one copy of the seeded domain
// code. seedLast puts that code at the end, so the scan's early exit (it
// stops once both ddd marks can no longer change) cannot skip the walk;
// seed first measures that exit. Filler identifiers are neutral: no
// business suffix, guard keyword, Err prefix, or state name, so they
// settle neither mark. A head longer than peekBytes, as this bench once
// timed, charges the mask for bytes peek never reads and lets a walk
// regression past the settling identifiers pass unseen.
func domainBenchHead(seedLast bool) []byte {
	seed := "package order\n\ntype OrderAggregateRoot struct { Status int }\n\n" +
		"func (o *Order) ApprovePayment(amount Money) error {\n" +
		"\tif o.Status == Rejected { return ErrInvalid }\n" +
		"\tif amount.IsNegative() { return errors.New(\"negative money\") }\n" +
		"\to.balance = o.balance.Subtract(amount)\n\treturn nil\n}\n\n"
	const filler = "func w0001(x int) int { return x }\n"
	var sb strings.Builder
	for sb.Len()+len(filler)+len(seed) <= peekBytes {
		sb.WriteString(filler)
	}
	for sb.Len()+len(seed) < peekBytes {
		sb.WriteByte('\n')
	}
	fillerText := sb.String()
	if seedLast {
		return []byte(fillerText + seed)
	}
	return []byte(seed + fillerText)
}

// BenchmarkDomainSignals times the domain scan over one peekBytes head in
// the two cost classes production holds: a head that settles both marks
// only at its end, and one that settles them at its start and exits. The
// head is probed once before the timer: a scan that marked nothing would
// time its entry checks and report them as the cost of the walk, so the
// probe fails unless the seeded code lands both marks. Fresh signals are
// built under StopTimer, so their maps are the harness's cost, not the
// scan's; peek reuses one signals across files, and fresh state prices
// the cold scan that sets the marks.
func BenchmarkDomainSignals(b *testing.B) {
	for _, tc := range []struct {
		name     string
		seedLast bool
	}{
		{"walks_to_seed_at_end", true},
		{"settles_on_seed_at_start", false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			head := domainBenchHead(tc.seedLast)
			if len(head) != peekBytes {
				b.Fatalf("bench head is %d bytes, want one peek head of %d bytes", len(head), peekBytes)
			}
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
				b.StopTimer()
				s := freshSignals()
				b.StartTimer()
				domainSignals(&s, "domain/order.go", head)
				if s.mark["ddd_model"] == 0 || s.mark["ddd_behavior"] == 0 {
					b.Fatalf("iteration %d set no ddd mark: timed scan never reaches its walk", i)
				}
			}
		})
	}
}

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"maps"
	"testing"
	"time"
)

// domainMarks keeps only the signals the domain scan owns: the shared-mask
// path runs testSignals first, which records test marks of its own.
func domainMarks(s signals) map[string]int {
	marks := map[string]int{}
	for _, key := range []string{"ddd_model", "ddd_behavior"} {
		if n := s.mark[key]; n > 0 {
			marks[key] = n
		}
	}
	return marks
}

// TestDomainScanSharedMaskMatchesReference reruns the comparison the
// mask-sharing optimization rests on: domainSignals masks the head itself,
// while the shipped path reuses the mask testSignals already built for the
// same head. A mask built with a different expression, or one the domain walk
// stops agreeing with, changes the marks here instead of in a benchmark no
// gate compares. The heads carry domain vocabulary inside comments, quoted
// strings and docstrings, where a missing or narrower mask changes what the
// identifier walk sees.
func TestDomainScanSharedMaskMatchesReference(t *testing.T) {
	rels := []string{
		"domain/order.go",
		"src/domain/email.py",
		"lending/Patron.java",
		"wallet.rs",
		"checkout.ts",
		"internal/order/approve.go",
	}
	heads := []string{
		"package order\n\n// class OrderAggregateRoot { func Approve() { if x { } } }\ntype Order struct { Status int }\nfunc (o *Order) Approve() error { if o.Status == Rejected { return ErrInvalid }; return nil }\n",
		"class Order:\n    \"\"\"class AggregateRoot: def approve(self): if self.status: raise Invalid\"\"\"\n    def approve(self):\n        if self.status == REJECTED:\n            raise InvalidOrder()\n",
		"const s = `class Order { approve() { if (x) {} } }`;\nexport function approveOrder(order: Order) { if (order.status) throw new Error(); }\n",
		"// @Aggregate class Patron\n@Aggregate\nclass Patron { void borrow(Book b) { if (b == null) throw new IllegalArgumentException(); } }\n",
		"# class Wallet: def debit(self, n):\nclass Wallet:\n    def debit(self, n):\n        if self.balance < n:\n            raise InsufficientFunds()\n",
		"/* fn settle(account: Account) */\npub fn settle(account: Account) { if account.balance == 0 { panic!(); } }\n",
		"package x\n// @Aggregate class Order { func approve() { if status == Rejected { } } }\n",
	}
	masked, differed := 0, 0
	for _, rel := range rels {
		for _, head := range heads {
			ref := freshSignals()
			domainSignals(&ref, rel, []byte(head))

			got := freshSignals()
			code := testSignals(&got, rel, []byte(head))
			if code != nil {
				masked++
			}
			domainSignalsCode(&got, rel, []byte(head), code)

			if !maps.Equal(domainMarks(ref), domainMarks(got)) {
				t.Errorf("%s %q: shared mask gives %v, reference gives %v",
					rel, head, domainMarks(got), domainMarks(ref))
			}

			// The same head with no mask at all stands in for a mask that
			// stopped masking: if it reads like the reference, this corpus
			// cannot tell a shared mask from none and the check above is
			// vacuous.
			unmasked := freshSignals()
			domainSignalsCode(&unmasked, rel, []byte(head), []byte(head))
			if !maps.Equal(domainMarks(ref), domainMarks(unmasked)) {
				differed++
			}
		}
	}
	// Without a masked case the comparison above would only ever exercise
	// the nil path, where both sides build the same mask, and would pass
	// even if the shared mask were never handed over.
	if masked == 0 {
		t.Fatal("no case shared a mask; the comparison never reached the optimized path")
	}
	if differed == 0 {
		t.Fatal("no case read differently without a mask; the corpus cannot distinguish a shared mask from none")
	}
}

// Comments, shell, SQL, prose and test trees hold no domain evidence.
func TestDomainScanReadsOnlyProductionCode(t *testing.T) {
	const seed = "type OrderAggregateRoot struct { Status int }\nfunc Approve() { if Status { return ErrBad } }\n"
	for rel, want := range map[string]bool{
		"domain/order.go": true, "domain/order_test.go": false, "domain/OrderTest.java": false,
		"tests/domain/order.go": false, "specs/domain/order.rb": false, "examples/domain/order.go": false,
		"domain/order.sql": false, "domain/order.sh": false, "domain/notes.md": false,
	} {
		for head, want := range map[string]bool{seed: want, "/*\n" + seed + "*/\n": false} {
			s, err := scan(tree(t, rel+"\x00"+head), nil, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.mark["ddd_model"] > 0; got != want {
				t.Errorf("%s %q: ddd_model = %v, want %v", rel, head, got, want)
			}
			if got := s.mark["ddd_behavior"] > 0; got != want {
				t.Errorf("%s %q: ddd_behavior = %v, want %v", rel, head, got, want)
			}
		}
	}
}

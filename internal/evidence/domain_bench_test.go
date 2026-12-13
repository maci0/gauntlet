// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"regexp"
	"strings"
	"testing"
)

// TestMaskNonCodePinsRegexSemantics pins maskNonCode to the former
// domainNonCode regex: each non-code span becomes one space, code bytes
// pass through, line comments keep their newline, unterminated spans run
// to EOF, and backslash escapes hold inside quoted literals.
// The trailing-backslash rows below pin the one departure documented
// on maskNonCode: the regex left that tail verbatim, the scan masks it.
func TestMaskNonCodePinsRegexSemantics(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a/*x*/b", "a b"},
		{"a/*x", "a "},
		{"a//x\nb", "a \nb"},
		{"a#x\nb", "a \nb"},
		{"a/*x\n*/b", "a b"},
		{`a"x\"y"b`, "a b"},
		{`a'x\'y'b`, "a b"},
		{"a`x`b", "a b"},
		{"a`x", "a "},
		{`a"""x"""b`, "a b"},
		{"a'''x'''b", "a b"},
		{`a"""x`, "a "},
		{"a\"x", "a "},
		{`a"x\`, "a "},
		{`a'x\`, "a "},
		{`"#\`, " "},
		{"OrderAggregateRoot", "OrderAggregateRoot"},
		{"s := \"hi\" // c\nt := 1", "s :=    \nt := 1"},
	} {
		if got := string(maskNonCode([]byte(tc.in))); got != tc.want {
			t.Errorf("maskNonCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, s := range []string{"", "a", "ABC", "A/B/C.GO", "already/lower.go", "Mix_ED--x"} {
		if got, want := foldKey(s), strings.ToLower(s); got != want {
			t.Errorf("foldKey(%q) = %q, want %q", s, got, want)
		}
	}
}

// TestIsDomainArrowPinsRegexSemantics pins isDomainArrow to the former
// domainArrow regex, as TestMaskNonCodePinsRegexSemantics pins maskNonCode.
// The regex was: ^=\\s*(?:async\\s+)?(?:\\([^{};\\n]*\\)|[A-Za-z_$][A-Za-z_0-9$]*)\\s*=>
// Each case below is the regex's answer, rest starting with "=". The rows
// the hand scan needed care on are pinned by name: the bare-async fallback
// (=async => reads async as the identifier, the prefixed path alone would
// miss it), the greedy last-closer choice ((a) => (b) still matches only
// via the earlier closer), and a forbidden byte ending the paren search.
// A future edit that breaks one of these changes which identifiers count
// as callable arrows, and with it the domain marks, silently.
func TestIsDomainArrowPinsRegexSemantics(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"= x =>", true},
		{"=async x =>", true},
		{"= async =>", true},
		{"=(a, b) =>", true},
		{"=(a) => (b) =>", true},
		{"=x=>", true},
		{"=$_x9 =>", true},
		{"= async (a) =>", true},
		{"=", false},
		{"= ", false},
		{"= 9x =>", false},
		{"= (a =>", false},
		{"= (a;b) =>", false},
		{"= (a\nb) =>", false},
		{"= x => y", true},
		{"= x", false},
		{"= _ =>", true},
		{"= $ =>", true},
		{"= async =>", true},
		{"= asyncx =>", true},
		{"= (a) x =>", false},
	} {
		if got := isDomainArrow([]byte(tc.in)); got != tc.want {
			t.Errorf("isDomainArrow(%q) = %v, want %v (former domainArrow regex)", tc.in, got, tc.want)
		}
	}
}

// TestDomainPathMatchersPinRegexSemantics pins isDomainPath, isTacticalPath,
// and hasAggregateAnnotation to the former regexes they replaced.
func TestDomainPathMatchersPinRegexSemantics(t *testing.T) {
	domainPathRE := regexp.MustCompile(`(?:^|/)(?:domain|domains|aggregates?|value[_-]?objects?|bounded[_-]?contexts?)(?:/|$)`)
	tacticalPathRE := regexp.MustCompile(`(?:^|[/._-])(?:aggregates?|value[_-]?objects?|domain[_-]?events?|bounded[_-]?contexts?)(?:[/._-]|$)`)
	aggAnnRE := regexp.MustCompile(`@(?:[A-Za-z_][A-Za-z_0-9]*\.)*[Aa]ggregate\b`)

	paths := []string{
		"", "domain", "domains", "domain/order.go", "a/domains/b.go", "subdomain/order.go", "domain2/order.go",
		"aggregate", "aggregates", "a/aggregate/b", "a/aggregates/b", "a/my_aggregate/b", "a/aggregate_root.go",
		"valueobject", "valueobjects", "value_object", "value_objects", "value-object", "value-objects",
		"a/value_objects/money.go", "a/value-object.ts", "value_value_object", "value__object",
		"domainevent", "domainevents", "domain_event", "domain_events", "domain-event", "domain-events",
		"a/domain_events.go", "a/domain-events/x.go", "domain_domain_event.go",
		"boundedcontext", "boundedcontexts", "bounded_context", "bounded_contexts", "bounded-context", "bounded-contexts",
		"a/bounded-contexts/billing.go", "a/bounded_context.rs", "boundedcontexts2/x.go",
		"aggregates_x.go", "aggregatesx.go", "aggregate_s.go", "_aggregate", "foo.aggregate.ts",
		"src/order.go", "internal/api/handler.go", "///domain///", "/aggregates/",
	}
	for _, p := range paths {
		if got, want := isDomainPath(p), domainPathRE.MatchString(p); got != want {
			t.Errorf("isDomainPath(%q) = %v, want %v", p, got, want)
		}
		if got, want := isTacticalPath(p), tacticalPathRE.MatchString(p); got != want {
			t.Errorf("isTacticalPath(%q) = %v, want %v", p, got, want)
		}
	}

	anns := []string{
		"", "@", "@Aggregate", "@aggregate", "@AggregateRoot", "@aggregate2",
		"@org.axonframework.modelling.command.Aggregate",
		"@com.example.aggregate\nclass X {}",
		"@Aggregate.foo", "@foo.bar.Aggregate()", "@foo..Aggregate",
		"@123.Aggregate", "@_a1.b_2.Aggregate ", "@$a.Aggregate",
		"user@example.com @Aggregate", "user@aggregate.com", "@foo.Aggregate_x",
	}
	for _, s := range anns {
		if got, want := hasAggregateAnnotation([]byte(s)), aggAnnRE.Match([]byte(s)); got != want {
			t.Errorf("hasAggregateAnnotation(%q) = %v, want %v", s, got, want)
		}
	}
}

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

// domainBenchSink is package-level so the compiler cannot delete a timed
// domainSignals call as dead work. A result read only inside the loop
// (the marks check below) lets the compiler keep the flag writes and drop
// the mask and walk that price them: map writes are the visible effect,
// the walk behind them is not proven live by the check that reads it.
var domainBenchSink int

// BenchmarkDomainSignals times the domain scan over one peekBytes head in
// the two cost classes production holds: a head that settles both marks
// only at its end, and one that settles them at its start and exits. The
// head is probed once before the timer: a scan that marked nothing would
// time its entry checks and report them as the cost of the walk, so the
// probe fails unless the seeded code lands both marks there and in the
// timed sink (the sink check after the loop is the per-sub-benchmark
// verdict: a scan that settled early would still pass a marks-only probe
// while timing the early exit). Each disjunct that can land a mark gets
// an isolated probe below on a path where no other disjunct can: on the
// seed's domain path either mark has a second route (behavior through
// model+state+rejection, model through aggregate+business), so a walk
// deleted there -- the operation prefixes, say -- leaves both marks set
// on a domain path while the timed loop drops its cost and reports the
// drop as a speed-up. Fresh signals are
// built under StopTimer, so their maps are the harness's cost, not the
// scan's; peek reuses one signals across files, and fresh state prices
// the cold scan that sets the marks. The marks are reset ({0, 0}) under
// StopTimer each iteration and the sum lands in domainBenchSink: reusing
// settled marks would time the early exit, and a sink the compiler cannot
// prove dead forces the mask and walk to materialize every iteration.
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
			probeDomainDisjuncts(b, head)
			probe := freshSignals()
			domainSignals(&probe, "domain/order.go", head)
			for _, key := range []string{"ddd_model", "ddd_behavior"} {
				if probe.mark[key] == 0 {
					b.Fatalf("seeded head set no %s mark: the timed scan never reaches its walk", key)
				}
			}
			// One signals value reused across iterations, its marks reset under
			// StopTimer: freshSignals per iteration paid six map allocations
			// the scan never pays (peek reuses one signals across files), so
			// the figure priced the harness beside the cold scan it names.
			// Each iteration's marks are still checked, not just the probe's:
			// a scan that stopped marking between probe and loop would
			// otherwise be timed as the empty path it leaves.
			s := freshSignals()
			// Time peek's folded entry, not the domainSignals wrapper no
			// production path calls: peek folds the path and reads
			// domPath once per file, then calls domainSignalsFolded with
			// both, so the wrapper's per-iteration fold and domainPath
			// scan priced a path handling peek already hoisted out --
			// and a regression that re-folded or re-scanned per file in
			// peek would pass this figure unseen. Both values are
			// precomputed here under StopTimer, as peek computes them
			// once per file outside this call.
			lowerPath := foldKey("domain/order.go")
			domPath := isDomainPath(lowerPath)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				s.mark["ddd_model"] = 0
				s.mark["ddd_behavior"] = 0
				b.StartTimer()
				domainSignalsFolded(&s, "domain/order.go", head, nil, lowerPath, domPath, true)
				if s.mark["ddd_model"] == 0 || s.mark["ddd_behavior"] == 0 {
					b.Fatalf("iteration %d set no ddd mark: timed scan never reaches its walk", i)
				}
				domainBenchSink = s.mark["ddd_model"] + s.mark["ddd_behavior"]
			}
			if domainBenchSink != 2 {
				b.Fatalf("domainBenchSink = %d, want both marks set (2)", domainBenchSink)
			}
		})
	}
}

// probeDomainDisjuncts pins each route to a domain mark with a head only
// that route can land, run before the timer. The timed seed sits on a
// domain path, where behavior also lands through model with
// state+rejection and model also lands through aggregate with business:
// deleting the operation walk, the constructor walk, one of those suffix
// walks, or the mask build itself drops its cost from the timed loop
// while both marks still stand. Every case below closes the other
// routes -- off a domain path the state+rejection route cannot land,
// without a business suffix the aggregate route cannot, a head whose
// only seed sits in a comment or a literal lands nothing only while the
// mask still blanks it, and the tactical-path, annotation and arrow
// rows each close every sibling route -- and asserts the mark that
// route alone earns, unset where its sibling route is absent.
func probeDomainDisjuncts(b *testing.B, seedHead []byte) {
	b.Helper()
	for _, tc := range []struct {
		name                 string
		rel, head            string
		wantModel, wantBehav int
	}{
		{name: "operation off domain path", rel: "src/order.go", head: string(seedHead), wantModel: 1, wantBehav: 1},
		{name: "constructor only", rel: "src/order.go", head: "package x\nfunc NewMoney() Money { if true { return } }\ntype Order struct{}\n", wantModel: 0, wantBehav: 1},
		{name: "invariant only", rel: "domain/order.go", head: "package x\nfunc ValidateOrder(x int) int { return x }\n", wantModel: 0, wantBehav: 1},
		{name: "state and rejection", rel: "domain/order.go", head: "package x\ntype T struct { Status int }\nfunc f() { if x { return ErrBad } }\n", wantModel: 0, wantBehav: 1},
		// The three rows below are routes the seed's marks cannot pin: on
		// a domain path model also lands through aggregate+business, and
		// behavior through business+operation/constructor, so dropping
		// any one of these routes costs the timed loop its walk while
		// both marks still stand. Each row closes every sibling route.
		// tacticalPath alone: a model keyword on a tactical segment, no
		// suffix, business word, @ or aggregate.
		{name: "tactical path only", rel: "aggregates/x.go", head: "package x\ntype T struct{}\n", wantModel: 1, wantBehav: 0},
		// aggregateAnnotation alone: @Aggregate with a model keyword, no
		// suffix, business word, tactical segment or aggregate identifier.
		{name: "aggregate annotation only", rel: "src/patron.java", head: "package x\n@Aggregate\nclass Patron {}\n", wantModel: 1, wantBehav: 0},
		// isDomainArrow alone, on its two paths: model+state+rejection
		// with a callable identifier only through the arrow (no '('),
		// no business suffix for the operation route to land behavior.
		// Deleting the arrow check drops both marks here.
		{name: "arrow paren only", rel: "domain/order.go", head: "package x\ntype T struct { Status int }\nfunc f() { return ErrBad }\nvar validateThing = (a) => b\n", wantModel: 0, wantBehav: 1},
		{name: "arrow plain only", rel: "domain/order.go", head: "package x\ntype T struct { Status int }\nfunc f() { return ErrBad }\nvar validateThing = a => b\n", wantModel: 0, wantBehav: 1},
		{name: "tactical only", rel: "src/x.go", head: "package x\ntype orderAggregateRoot struct{}\n", wantModel: 1, wantBehav: 0},
		{name: "aggregate with business", rel: "src/x.go", head: "package x\ntype OrderAggregate struct{}\ntype Order struct{}\n", wantModel: 1, wantBehav: 0},
		{name: "seed in comment", rel: "domain/order.go", head: "// func type OrderAggregateRoot ApprovePayment ErrInvalid if Status\npackage x\n", wantModel: 0, wantBehav: 0},
		{name: "seed in literal", rel: "domain/order.go", head: "package x\nvar s = \"func type OrderAggregateRoot ApprovePayment ErrInvalid if Status\"\n", wantModel: 0, wantBehav: 0},
	} {
		s := freshSignals()
		domainSignals(&s, tc.rel, []byte(tc.head))
		if got := s.mark["ddd_model"]; got != tc.wantModel {
			b.Fatalf("%s probe: ddd_model = %d, want %d (the route it pins stopped landing its mark, so the timed loop would drop its walk and report the drop as a speed-up)", tc.name, got, tc.wantModel)
		}
		if got := s.mark["ddd_behavior"]; got != tc.wantBehav {
			b.Fatalf("%s probe: ddd_behavior = %d, want %d (the route it pins stopped landing its mark, so the timed loop would drop its walk and report the drop as a speed-up)", tc.name, got, tc.wantBehav)
		}
	}
}

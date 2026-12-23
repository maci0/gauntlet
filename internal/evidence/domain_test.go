// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// scanDomain runs the domain scan as headScan does over one file.
func scanDomain(s *signals, rel string, head []byte) {
	if f := fileAt(rel); wantsDomain(s, f) {
		domainSignals(s, f, maskNonCode(nil, head, f.ext == ".rs"))
	}
}

var (
	nonCodeRE = regexp.MustCompile(`(?s)/\*.*?(?:\*/|\z)|//[^\n]*|#[^\n]*|` +
		`""".*?(?:"""|\z)|'''.*?(?:'''|\z)|` +
		`"(?:\\.|[^"\\])*(?:"|\\?\z)|'(?:\\.|[^'\\])*(?:'|\\?\z)|` + "`[^`]*(?:`|\\z)")
	identRE     = regexp.MustCompile(`[A-Za-z_$][A-Za-z_0-9$]*`)
	arrowRE     = regexp.MustCompile(`^=\s*(?:async\s+)?(?:\([^{};\n]*\)|[A-Za-z_$][A-Za-z_0-9$]*)\s*=>`)
	callOrSetRE = regexp.MustCompile(`^[\s\v]*[(=]`)
	annotateRE  = regexp.MustCompile(`@(?:[A-Za-z_][A-Za-z_0-9]*\.)*[Aa]ggregate\b`)
	domainRE    = regexp.MustCompile(`(?:^|/)(?:domain|domains|aggregates?|value[_-]?objects?|bounded[_-]?contexts?)(?:/|$)`)
	tacticalRE  = regexp.MustCompile(`(?:^|[/._-])(?:aggregates?|value[_-]?objects?|domain[_-]?events?|bounded[_-]?contexts?)(?:[/._-]|$)`)
)

// referenceDomain states the domain rules over regexes and strings, one
// identifier at a time and with no early exit.
func referenceDomain(lowerPath, code string) (model, behavior bool) {
	hasAny := func(name string, table [][]byte, match func(s, part string) bool) bool {
		return slices.ContainsFunc(table, func(part []byte) bool { return match(name, string(part)) })
	}
	upper := func(c byte) bool { return 'A' <= c && c <= 'Z' }
	domPath := domainRE.MatchString(lowerPath)
	tactical := annotateRE.MatchString(code) || tacticalRE.MatchString(lowerPath)
	var keyword, aggregate, business, operation, guarded, invariant, state, rejection bool
	for _, span := range identRE.FindAllStringIndex(code, -1) {
		raw, rest := code[span[0]:span[1]], code[span[1]:]
		lower := strings.ToLower(raw)
		name := strings.ReplaceAll(lower, "_", "")
		if len(name) < 2 {
			continue
		}
		business = business || hasAny(name, domainBusinessSuffixes, strings.HasSuffix)
		tactical = tactical || hasAny(name, domainTacticalSuffixes, strings.HasSuffix)
		aggregate = aggregate || upper(raw[0]) && strings.HasSuffix(name, "aggregate")
		rejection = rejection || strings.HasPrefix(raw, "Err")
		if next := callOrSetRE.FindString(rest); strings.HasSuffix(next, "(") ||
			next != "" && arrowRE.MatchString(rest[len(next)-1:]) {
			operation = operation || hasAny(name, domainValueNames, func(s, value string) bool {
				return s == value || strings.HasSuffix(s, value) && strings.HasPrefix(lower, "new")
			}) || hasAny(lower, domainOperationPrefixes, func(s, prefix string) bool {
				return strings.HasPrefix(s, prefix) && (len(s) == len(prefix) || s[len(prefix)] == '_' || upper(raw[len(prefix)]))
			})
			if hasAny(name, domainGuardPrefixes, strings.HasPrefix) {
				guarded, invariant = true, true
			}
		}
		switch name {
		case "raise", "throw", "assert":
			guarded, rejection = true, true
		case "if", "match", "guard", "switch":
			guarded = true
		case "state", "status":
			state = true
		case "fn", "def", "fun", "func", "type", "enum", "impl", "class", "struct", "record", "function", "interface":
			keyword = true
		}
	}
	return keyword && (tactical || aggregate && (business || domPath)),
		guarded && (business && operation || keyword && (invariant || state && rejection) && domPath)
}

// The hand-written scanners agree with the regexes and the plain walk they
// stand in for, on any head and any path a reviewed tree can hold.
func FuzzDomainScanMatchesReference(f *testing.F) {
	for _, rel := range []string{"domain/order.go", "lending/Patron.java", "src/value_objects/money.ts", "aggregates/x.py"} {
		for _, head := range []string{
			"package order\n\n// class OrderAggregateRoot { func Approve() { if x { } } }\ntype Order struct { Status int }\nfunc (o *Order) Approve() error { if o.Status == Rejected { return ErrInvalid }; return nil }\n",
			"class Order:\n    \"\"\"class AggregateRoot: def approve(self): if self.status: raise Invalid\"\"\"\n    def approve(self):\n        if self.status == REJECTED:\n            raise InvalidOrder()\n",
			"const s = `class Order { approve() { if (x) {} } }`;\nexport function approveOrder(order: Order) { if (order.status) throw new Error(); }\n",
			"// @Aggregate class Patron\n@com.example.Aggregate\nclass Patron { void borrow(Book b) { if (b == null) throw new IllegalArgumentException(); } }\n",
			"const place_order = async (a, b) => { check_invariant(a) }\nconst validateThing = async => b\nconst newMoney = x => x\n",
			"a\"x\\\"y\"b 'x\\' /* open",
			"'''x''' \"\"\"y `z",
			"a\"x\\",
			"\xff\xfe@$a.Aggregate @a..aggregate\x00 = (a;b) => (c) =>",
			"approve\v(x) approve\f\r\n= (a) x =>",
			"0123456789abcdef0123456789abcdef/ 0123456789abcde'0123456789abcde#",
		} {
			f.Add(rel, head)
		}
	}
	f.Fuzz(func(t *testing.T, rel, head string) {
		if len(head) > peekBytes {
			return
		}
		lower := foldKey(rel)
		if got, want := isDomainPath(lower), domainRE.MatchString(lower); got != want {
			t.Fatalf("isDomainPath(%q) = %v, want %v", lower, got, want)
		}
		if got, want := isTacticalPath(lower), tacticalRE.MatchString(lower); got != want {
			t.Fatalf("isTacticalPath(%q) = %v, want %v", lower, got, want)
		}
		code := maskNonCode(make([]byte, 7), []byte(head), false)
		if want := nonCodeRE.ReplaceAllLiteralString(head, " "); string(code) != want {
			t.Fatalf("maskNonCode(%q) = %q, want %q", head, code, want)
		}
		if got, want := hasAggregateAnnotation(code), annotateRE.Match(code); got != want {
			t.Fatalf("hasAggregateAnnotation(%q) = %v, want %v", code, got, want)
		}
		for i := range len(head) {
			if head[i] == '=' {
				if got, want := isDomainArrow([]byte(head[i:])), arrowRE.MatchString(head[i:]); got != want {
					t.Fatalf("isDomainArrow(%q) = %v, want %v", head[i:], got, want)
				}
			}
		}
		s := freshSignals()
		domainSignals(&s, file{lower: lower}, code)
		model, behavior := referenceDomain(lower, string(code))
		if got := s.mark["ddd_model"] > 0; got != model {
			t.Fatalf("%q %q: ddd_model = %v, want %v", lower, code, got, model)
		}
		if got := s.mark["ddd_behavior"] > 0; got != behavior {
			t.Fatalf("%q %q: ddd_behavior = %v, want %v", lower, code, got, behavior)
		}
	})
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

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import "strings"

// semanticEntry is the search vocabulary for one bundled review: the words
// and natural requests a person would type to find it, derived from the
// review prompt's own subject matter. It exists so the web UI's review
// search can match intent ("improve ui appearance", "batch is slow")
// instead of only the review's name and one-line summary.
type semanticEntry struct {
	Keywords []string
	Phrases  []string
	Layman   string
}

// semanticTerms maps a bundled review's stem (without the "-review"
// suffix) to its search vocabulary. Project and prompt-dir reviews have
// no entry: their search falls back to name, summary, and goal text. The
// table is curated from the prompt bodies in prompts/;
// TestSemanticTermsCoverBundledReviews holds every bundled review present
// with a non-empty vocabulary.
func (r Review) semantic() (semanticEntry, bool) {
	if e, ok := semanticTerms[r.Name]; ok {
		return e, true
	}
	e, ok := semanticTerms[strings.TrimSuffix(r.Name, "-review")]
	return e, ok
}

// Keywords returns the search terms a person would type to find this review.
func (r Review) Keywords() []string {
	if e, ok := r.semantic(); ok {
		return e.Keywords
	}
	return nil
}

// Phrases returns the natural-language requests that should find this review.
func (r Review) Phrases() []string {
	if e, ok := r.semantic(); ok {
		return e.Phrases
	}
	return nil
}

// Layman is a one-sentence plain-English statement of what the review checks.
func (r Review) Layman() string {
	if e, ok := r.semantic(); ok {
		return e.Layman
	}
	return ""
}

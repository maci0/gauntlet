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

// semantic is the review's entry in semanticTerms, which is keyed by stem
// (no "-review" suffix) and curated from the prompt bodies in prompts/. A
// review under any other name has none, and its search falls back to name,
// summary, and goal text.
func (r Review) semantic() semanticEntry {
	return semanticTerms[strings.TrimSuffix(r.Name, "-review")]
}

// Keywords returns the search terms a person would type to find this review.
func (r Review) Keywords() []string { return r.semantic().Keywords }

// Phrases returns the natural-language requests that should find this review.
func (r Review) Phrases() []string { return r.semantic().Phrases }

// Layman is a one-sentence plain-English statement of what the review checks.
func (r Review) Layman() string { return r.semantic().Layman }

// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// Sets are shorthands usable anywhere a review name is: --reviews quick,
// --exclude frontend, --reviews backend,llm-review. Names missing from the
// available set are dropped silently, so a set stays usable when a
// --prompt-dir carries only some of them.
var Sets = map[string][]string{
	// Applies to essentially any codebase, cheapest useful pass.
	"quick": {
		"code-review", "sec-review", "error-review", "functionality-review",
		"test-review",
	},
	// Quick plus the broadly applicable quality and hygiene reviews.
	"standard": {
		"code-review", "sec-review", "error-review", "functionality-review",
		"test-review", "tdd-review", "perf-review", "deps-review", "doc-review",
		"arch-review", "design-review", "specs-review", "concurrency-review",
		"minimalism-review", "slop-review", "perfectionism-review",
		"lint-review", "compat-review",
		"time-review", "numerics-review", "memory-review", "resource-review",
	},
	"security": {
		"sec-review", "deps-review", "privacy-review", "config-review",
		"fuzz-review", "llm-review", "threat-review", "authz-review",
	},
	"frontend": {
		"ux-review", "a11y-review", "uislop-review", "i18n-review",
		"responsiveness-review", "prefetch-review",
		"webperf-review", "mobile-review", "memory-review", "power-review", "unicode-review",
	},
	"backend": {
		"api-review", "db-review", "error-review", "concurrency-review",
		"idempotency-review", "o11y-review", "perf-review", "memory-review", "dst-review",
		"authz-review", "cache-review", "dr-review", "ddd-review",
	},
	// Kubernetes manifests, kustomize, Helm charts, and the Argo CD / Flux
	// delivery layer, plus the existing reviews that share that ground.
	"devops": {
		"k8s-review", "gitops-review", "helm-review", "container-review",
		"infra-review", "sec-review", "dr-review",
	},
	// Repos that ship instructions for AI agents.
	"agents": {
		"prompt-review", "skills-review", "agentrules-review", "llm-review",
	},
	"shipping": {
		"release-review", "pkg-review", "build-review", "deps-review",
		"doc-review", "cli-review", "sdk-review", "infra-review",
		"container-review", "dx-review",
	},
	// Real-time 3D rendering: the renderer, its assets, clips and GPU cost.
	"3d-graphics": {
		"render-review", "assetpipe-review", "animation-review",
		"gfxassets-review", "gpuperf-review", "gpubench-review",
		"numerics-review", "memory-review", "resource-review",
	},
	// GPU frame cost and how it is measured, with what the GPU draws and loads.
	"gpu-performance": {
		"gpuperf-review", "gpubench-review", "gfxassets-review",
		"render-review", "bench-review",
	},
	// Processor time: hot loops, vector lanes, threads, numerics and benchmarks.
	"cpu-performance": {
		"hotpath-review", "simd-review", "bench-review", "perf-review",
		"concurrency-review", "numerics-review", "memory-review", "power-review",
	},
	// User-visible delay from input to usable content.
	"perceived-performance": {
		"responsiveness-review", "prefetch-review", "ux-review", "webperf-review",
		"mobile-review", "perf-review", "cache-review", "memory-review",
		"concurrency-review", "bench-review", "o11y-review", "a11y-review",
	},
	// Games: rules, loop, netcode, drawing, assets, speed and seeded replay.
	"game-development": {
		"gamearch-review", "gameloop-review", "responsiveness-review", "netcode-review",
		"render-review", "assetpipe-review", "animation-review",
		"gfxassets-review", "gpuperf-review", "hotpath-review", "simd-review",
		"bench-review", "dst-review", "concurrency-review", "numerics-review",
		"memory-review", "resource-review", "power-review",
	},
	// The edit-to-result wait: compile and gate time, and the build they use.
	"build-ci-speed": {
		"buildspeed-review", "cispeed-review", "build-review", "dx-review",
		"test-review", "lint-review",
	},
	// Tidiness: nothing missing, nothing extra, nothing inconsistent.
	"ocd": {
		"perfectionism-review", "minimalism-review", "slop-review",
		"code-review", "doc-review", "lint-review",
	},
}

// DynamicSets are computed from what discovery found rather than listed by name.
var DynamicSets = map[string]string{
	"all":     "every discovered review",
	"project": "only reviews found in the target tree, not the bundled set",
}

// Suggest is the reserved --reviews keyword: an agent inspects the repo and
// picks the relevant reviews. Flag parsing strips it from the list and sets
// the suggest step, so the rest of --reviews survives: suggest,sec schedules
// sec plus whatever the agent picks. It is not in DynamicSets because Expand
// never sees it: it is a flag-level request, not a set of names, and it needs
// an agent run plus confirmation before the loop starts.
const Suggest = "suggest"

// setNamesOnce computes SetNames once for the process. Sets and
// DynamicSets are compile-time constants no caller mutates (the map
// reads in Expand and pickGroups only look), so the sorted name list is
// immutable for the process life, like bundledNamesOnce. Without this
// every call rebuilt the list and paid a collation sort: pickGroups
// calls it once per launch, unknownError twice, and the catalog once
// per report, each for the same 16 names.
var setNamesOnce = sync.OnceValues(computeSetNames)

// SetNames lists every named set, sorted. The result is a copy;
// mutating it does not affect later calls.
func SetNames() []string {
	names, _ := setNamesOnce()
	return append([]string(nil), names...)
}

func computeSetNames() ([]string, error) {
	out := make([]string, 0, len(Sets)+len(DynamicSets))
	out = slices.AppendSeq(out, maps.Keys(Sets))
	out = slices.AppendSeq(out, maps.Keys(DynamicSets))
	fuzzy.Sort(out)
	return out, nil
}

// Expand turns a comma-separated list of review names and set names into
// review names, keeping order and repeats. Repeats are weight: naming a review
// or a set twice schedules its reviews twice per loop. The "-review" suffix
// may be omitted.
//
// emptyOK allows a set that matches nothing to be a no-op (used by --exclude,
// where excluding a set with no members is valid rather than a typo).
func (s Set) Expand(list, flag string, emptyOK bool) ([]string, error) {
	var out []string
	var emptySets []string
	unknown := map[string]bool{}

	for raw := range strings.SplitSeq(list, ",") {
		// Names are identity and discovery stores them NFC-normalized; a
		// decomposed spelling typed on the command line must find the same
		// review (see fuzzy.NFC). Lookup folds case too (see Set.Get):
		// SEC-review on disk must answer to sec, and ALL/Quick must still
		// name their sets.
		name := fuzzy.NFC(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		key := fuzzy.FoldKey(name)
		_, dynamic := DynamicSets[key]
		members, named := Sets[key]
		switch {
		case dynamic || named:
			var expanded []string
			switch {
			case key == "all":
				expanded = append(expanded, s.names...)
			case key == "project":
				expanded = s.ProjectNames()
			default:
				for _, m := range members {
					if r, ok := s.Get(m); ok {
						expanded = append(expanded, r.Name)
					}
				}
			}
			if len(expanded) == 0 {
				emptySets = append(emptySets, name)
			}
			out = append(out, expanded...)
		default:
			if r, ok := s.Get(name); ok {
				out = append(out, r.Name)
			} else if r, ok := s.Get(name + "-review"); ok {
				out = append(out, r.Name)
			} else {
				unknown[name] = true
			}
		}
	}

	if len(unknown) > 0 {
		return nil, s.unknownError(unknown, flag)
	}
	if len(emptySets) > 0 && len(out) == 0 && !emptyOK {
		return nil, fmt.Errorf("set(s) in %s matched no available reviews: %s",
			flag, strings.Join(emptySets, ", "))
	}
	return out, nil
}

// unknownError reports unknown names with "did you mean" hints. Suggestions
// match sets, full names, and suffixless stems, since all three are accepted
// input, and compare case-insensitively so ALL and Quick still hint.
func (s Set) unknownError(unknown map[string]bool, flag string) error {
	candidates := make([]string, 0, len(s.names)*2+len(Sets)+len(DynamicSets))
	candidates = append(candidates, s.names...)
	for _, n := range s.names {
		candidates = append(candidates, strings.TrimSuffix(n, "-review"))
	}
	// SetNames is immutable for the process life (see setNamesOnce), so one
	// copy serves both uses below verbatim: the second call rebuilt and
	// copied the same 16 names only to join them.
	setNames := SetNames()
	candidates = append(candidates, setNames...)

	names := slices.Collect(maps.Keys(unknown))
	fuzzy.Sort(names)

	described := make([]string, 0, len(names))
	for _, n := range names {
		if c := fuzzy.Closest(n, candidates); c != "" {
			described = append(described, fmt.Sprintf("%s (did you mean %q?)", n, c))
			continue
		}
		described = append(described, n)
	}
	return fmt.Errorf("unknown review(s) in %s: %s (Sets: %s; Reviews: %s)",
		flag, strings.Join(described, ", "),
		strings.Join(setNames, ", "), strings.Join(s.names, ", "))
}

package common

import (
	"cmp"
	"iter"
	"maps"
	"reflect"
	"slices"
)

// CartesianProduct yields independent tuples until the caller stops. No
// product size is computed, even for products larger than the host int.
func CartesianProduct(axes map[string][]any, excludes ...map[string]any) iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		if len(axes) == 0 {
			return
		}
		for _, values := range axes {
			if len(values) == 0 {
				return
			}
		}

		// Visit constrained axes first. Check each exclude as soon as its last
		// key is bound, skipping the entire subtree on a match.
		weights := map[string]int{}
		for _, rule := range excludes {
			for key := range rule {
				weights[key]++
			}
		}
		keys := slices.Sorted(maps.Keys(axes))
		slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(weights[b], weights[a]) })
		positions := make(map[string]int, len(keys))
		for i, key := range keys {
			positions[key] = i
		}
		checks := make([][]map[string]any, len(keys))
		for _, rule := range excludes {
			last := 0
			for key := range rule {
				last = max(last, positions[key])
			}
			checks[last] = append(checks[last], rule)
		}

		tuple := make(map[string]any, len(keys))
		next := make([]int, len(keys))
		for depth := 0; depth >= 0; {
			key := keys[depth]
			if next[depth] == len(axes[key]) {
				next[depth] = 0
				depth--
				continue
			}
			tuple[key] = axes[key][next[depth]]
			next[depth]++
			if excluded(tuple, checks[depth]) {
				continue
			}
			if depth+1 < len(keys) {
				depth++
				continue
			}
			if !yield(maps.Clone(tuple)) {
				return
			}
		}
	}
}

func excluded(tuple map[string]any, rules []map[string]any) bool {
Rules:
	for _, rule := range rules {
		for key, value := range rule {
			if !reflect.DeepEqual(tuple[key], value) {
				continue Rules
			}
		}
		return true
	}
	return false
}

// adr: 20261206204353

package secretimport

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlanOptions shape what an import writes (ADR-20261206204353 §4–§5).
type PlanOptions struct {
	Prefix      string
	Only        []string // keys after the prefix; empty keeps every key
	SkipInvalid bool
	Overwrite   bool
}

// Plan is what an import will do. Values ride only in Create and Overwrite.
type Plan struct {
	Create          []Pair   `json:"-"`
	Overwrite       []Pair   `json:"-"`
	SkippedExisting []string `json:"skipped_existing"`
	SkippedInvalid  []string `json:"skipped_invalid"`
	SkippedEmpty    []string `json:"skipped_empty"`
}

// Writes is every pair the plan writes, creates first.
func (p Plan) Writes() []Pair {
	return append(append([]Pair{}, p.Create...), p.Overwrite...)
}

// InvalidKeysError lists source keys that are not valid Gregale keys.
type InvalidKeysError struct{ Keys []string }

func (e *InvalidKeysError) Error() string {
	return fmt.Sprintf("%d key(s) are not valid Gregale keys (letters, digits and _, starting with a letter): %s; rename them in the source, add --prefix, or pass --skip-invalid; nothing was written",
		len(e.Keys), strings.Join(e.Keys, ", "))
}

// BuildPlan applies the options to the fetched pairs against the target's
// existing keys. It never writes.
func BuildPlan(pairs []Pair, existing map[string]bool, opts PlanOptions) (Plan, error) {
	plan := Plan{SkippedExisting: []string{}, SkippedInvalid: []string{}, SkippedEmpty: []string{}}
	only := map[string]bool{}
	for _, k := range opts.Only {
		only[k] = true
	}
	seen := map[string]bool{}
	var invalid []string
	for _, p := range pairs {
		key := opts.Prefix + p.Key
		if len(only) > 0 && !only[key] {
			continue
		}
		if api.ValidateSecretKey(key) != nil {
			invalid = append(invalid, key)
			continue
		}
		seen[key] = true
		switch {
		case p.Value == "":
			plan.SkippedEmpty = append(plan.SkippedEmpty, key)
		case existing[key] && !opts.Overwrite:
			plan.SkippedExisting = append(plan.SkippedExisting, key)
		case existing[key]:
			plan.Overwrite = append(plan.Overwrite, Pair{Key: key, Value: p.Value})
		default:
			plan.Create = append(plan.Create, Pair{Key: key, Value: p.Value})
		}
	}
	sort.Strings(invalid)
	if len(invalid) > 0 && !opts.SkipInvalid {
		return Plan{}, &InvalidKeysError{Keys: invalid}
	}
	if invalid != nil {
		plan.SkippedInvalid = invalid
	}
	var missing []string
	for k := range only {
		if !seen[k] && !slices.Contains(invalid, k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return Plan{}, fmt.Errorf("--only names key(s) the source does not have: %s; nothing was written", strings.Join(missing, ", "))
	}
	return plan, nil
}

// Keys lists the keys of pairs.
func Keys(pairs []Pair) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.Key
	}
	return out
}

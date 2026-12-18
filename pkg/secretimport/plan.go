// adr: 20261206204353

package secretimport

import (
	"errors"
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
	// ValueMaxBytes is the target owner's per-value limit; 0 skips the check.
	ValueMaxBytes int
}

// Plan is what an import will do. Values ride only in Create and Overwrite.
type Plan struct {
	Create          []Pair   `json:"-"`
	Overwrite       []Pair   `json:"-"`
	SkippedExisting []string `json:"skipped_existing"`
	SkippedInvalid  []string `json:"skipped_invalid"`
	SkippedEmpty    []string `json:"skipped_empty"`
	// TooLarge lists keys to write whose value is over ValueMaxBytes; an
	// import with any refuses before the first write.
	TooLarge []string `json:"too_large"`
	maxBytes int
}

// TooLargeError reports values over the per-value limit, or nil.
func (p Plan) TooLargeError() error {
	if len(p.TooLarge) == 0 {
		return nil
	}
	return fmt.Errorf("%d value(s) are over the plan's %d-byte limit per secret: %s; leave them out with --only",
		len(p.TooLarge), p.maxBytes, strings.Join(p.TooLarge, ", "))
}

// Writes is every pair the plan writes, creates first.
func (p Plan) Writes() []Pair {
	return append(append([]Pair{}, p.Create...), p.Overwrite...)
}

// InvalidKeysError lists source keys that are not valid Gregale keys.
type InvalidKeysError struct{ Keys []string }

func (e *InvalidKeysError) Error() string {
	return fmt.Sprintf("%d key(s) are not valid Gregale keys (letters, digits and _, starting with a letter): %s; rename them in the source, add --prefix, or pass --skip-invalid",
		len(e.Keys), strings.Join(e.Keys, ", "))
}

// BuildPlan applies the options to the fetched pairs against the target's
// existing keys. It never writes. The plan is complete even when an error is
// returned, so a dry run can show it next to the error: invalid keys (without
// SkipInvalid), --only keys the source lacks, and a key two source fields map
// to.
func BuildPlan(pairs []Pair, existing map[string]bool, opts PlanOptions) (Plan, error) {
	plan := Plan{SkippedExisting: []string{}, SkippedInvalid: []string{}, SkippedEmpty: []string{}, TooLarge: []string{}, maxBytes: opts.ValueMaxBytes}
	only := map[string]bool{}
	for _, k := range opts.Only {
		only[k] = true
	}
	seen := map[string]bool{}
	var invalid, duplicate []string
	for _, p := range pairs {
		key := opts.Prefix + p.Key
		if len(only) > 0 && !only[key] {
			continue
		}
		if api.ValidateSecretKey(key) != nil {
			invalid = append(invalid, key)
			continue
		}
		// Only a duplicate that would be imported is a problem: --only can
		// leave it out.
		if seen[key] {
			duplicate = append(duplicate, key)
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
		if opts.ValueMaxBytes > 0 && len(p.Value) > opts.ValueMaxBytes && (opts.Overwrite || !existing[key]) {
			plan.TooLarge = append(plan.TooLarge, key)
		}
	}
	sort.Strings(invalid)
	if invalid != nil {
		plan.SkippedInvalid = invalid
	}
	var errs []error
	if len(invalid) > 0 && !opts.SkipInvalid {
		errs = append(errs, &InvalidKeysError{Keys: invalid})
	}
	if len(duplicate) > 0 {
		sort.Strings(duplicate)
		errs = append(errs, fmt.Errorf("two source fields map to %s; rename one in the source, or leave it out with --only", strings.Join(slices.Compact(duplicate), ", ")))
	}
	var missing []string
	for k := range only {
		if !seen[k] && !slices.Contains(invalid, k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		errs = append(errs, fmt.Errorf("--only names key(s) the source does not have: %s", strings.Join(missing, ", ")))
	}
	return plan, errors.Join(errs...)
}

// Keys lists the keys of pairs.
func Keys(pairs []Pair) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.Key
	}
	return out
}

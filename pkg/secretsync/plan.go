// adr: 20261218082208

package secretsync

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
)

// Target is what the target holds when a run plans: the keys this sync owns,
// with the fingerprint of each one's current value, and every other key the
// target has (ADR-20261218082208 §3–§4).
type Target struct {
	Owned map[string]string // key -> fingerprint of the stored value
	Other map[string]bool   // keys the sync does not own
}

// Options shape one run.
type Options struct {
	Prefix string
	Only   []string // keys after the prefix; empty keeps every key
	// Adopt takes keys the target already has but the sync does not own:
	// their values are replaced and the sync owns them from then on.
	Adopt bool
	// ConfirmRemovals applies a run the large-removal guard stopped.
	ConfirmRemovals bool
	// ValueMaxBytes is the owner's per-value limit; 0 skips the check.
	ValueMaxBytes int
	// Fingerprint returns the fingerprint the store keeps for key=value, to
	// tell a changed value from an unchanged one without reading values.
	Fingerprint func(key, value string) string
}

// Plan is one run. Values ride only in Create, Update and Adopt.
type Plan struct {
	Create []secretimport.Pair `json:"-"`
	Update []secretimport.Pair `json:"-"`
	Adopt  []secretimport.Pair `json:"-"`
	Remove []string            `json:"remove"`
	// SkippedExisting are source keys the target has that the sync does not
	// own; Adopt takes them.
	SkippedExisting []string `json:"skipped_existing"`
	SkippedInvalid  []string `json:"skipped_invalid"`
	SkippedEmpty    []string `json:"skipped_empty"`
	TooLarge        []string `json:"too_large"`
	// Duplicates are keys two source fields map to (a 1Password label
	// repeated across sections, or two keys equal after the prefix). Which
	// value is meant is ambiguous, so the run is not applied.
	Duplicates []string `json:"duplicates"`
	// LargeRemoval is set when the run would remove every owned key, or more
	// than half of more than LargeRemovalFloor; the run is not applied
	// without ConfirmRemovals.
	LargeRemoval bool `json:"large_removal"`
}

// LargeRemovalFloor is the owned-key count up to which only removing every
// key trips the large-removal guard.
const LargeRemovalFloor = 4

// Changed reports whether applying the plan writes anything.
func (p Plan) Changed() bool {
	return len(p.Create)+len(p.Update)+len(p.Adopt)+len(p.Remove) > 0
}

// NewKeys is how many keys the target gains: the plan-limit check counts it.
func (p Plan) NewKeys() int { return len(p.Create) - len(p.Remove) }

// Blocked is why the plan must not be applied, or nil: values over the
// per-value limit, or a large removal that was not confirmed.
func (p Plan) Blocked() error {
	if len(p.Duplicates) > 0 {
		return &FetchError{Code: CodeSourceInvalid, Err: errors.New("two source fields map to " + strings.Join(p.Duplicates, ", ") + "; rename one in the source")}
	}
	if len(p.TooLarge) > 0 {
		return &FetchError{Code: CodeTargetLimit, Err: fmt.Errorf("%d value(s) are over the plan's per-secret limit: %v", len(p.TooLarge), p.TooLarge)}
	}
	if p.LargeRemoval {
		return fmt.Errorf("the source no longer has %d of the keys this sync owns; confirm the removal to apply it", len(p.Remove))
	}
	return nil
}

// BuildPlan compares the source with the target. Unlike a one-shot import it
// never fails on a bad key: an invalid or empty source key is skipped and
// named, so one stray key in Doppler does not stop every later run. An empty
// value never removes a key; only a key missing from the source does.
func BuildPlan(source []secretimport.Pair, target Target, opts Options) Plan {
	plan := Plan{Remove: []string{}, SkippedExisting: []string{}, SkippedInvalid: []string{}, SkippedEmpty: []string{}, TooLarge: []string{}, Duplicates: []string{}}
	only := map[string]bool{}
	for _, k := range opts.Only {
		only[k] = true
	}
	// First pass: the keys in scope and how often each appears.
	count := map[string]int{}
	for _, p := range source {
		key := opts.Prefix + p.Key
		if (len(only) == 0 || only[key]) && api.ValidateSecretKey(key) == nil {
			count[key]++
		}
	}
	seen := map[string]bool{}
	for _, p := range source {
		key := opts.Prefix + p.Key
		if len(only) > 0 && !only[key] {
			continue
		}
		if api.ValidateSecretKey(key) != nil {
			plan.SkippedInvalid = append(plan.SkippedInvalid, key)
			continue
		}
		if count[key] > 1 {
			// Neither copy is written, and an owned key is kept, not removed.
			if !seen[key] {
				plan.Duplicates = append(plan.Duplicates, key)
			}
			seen[key] = true
			continue
		}
		seen[key] = true
		if p.Value == "" {
			plan.SkippedEmpty = append(plan.SkippedEmpty, key)
			continue
		}
		pair := secretimport.Pair{Key: key, Value: p.Value}
		writes := true
		if fp, owned := target.Owned[key]; owned {
			if opts.Fingerprint != nil && fp == opts.Fingerprint(key, p.Value) {
				writes = false
			} else {
				plan.Update = append(plan.Update, pair)
			}
		} else if target.Other[key] {
			if opts.Adopt {
				plan.Adopt = append(plan.Adopt, pair)
			} else {
				plan.SkippedExisting = append(plan.SkippedExisting, key)
				writes = false
			}
		} else {
			plan.Create = append(plan.Create, pair)
		}
		if writes && opts.ValueMaxBytes > 0 && len(p.Value) > opts.ValueMaxBytes {
			plan.TooLarge = append(plan.TooLarge, key)
		}
	}
	for key := range target.Owned {
		// A key filtered out by --only, or skipped as empty, is kept: only a
		// key the source no longer has goes.
		if !seen[key] && (len(only) == 0 || only[key]) {
			plan.Remove = append(plan.Remove, key)
		}
	}
	sort.Strings(plan.Remove)
	sort.Strings(plan.SkippedInvalid)
	sort.Strings(plan.Duplicates)
	owned := len(target.Owned)
	removed := len(plan.Remove)
	plan.LargeRemoval = !opts.ConfirmRemovals && removed > 0 &&
		(removed == owned || (owned > LargeRemovalFloor && removed*2 > owned))
	return plan
}

// DigestInput is everything that decides what a run writes: the source
// pairs, the sync's options and the keys it owns. A run whose digest matches
// the last applied one writes nothing, so a changed --prefix or --only, or a
// key detached or removed in Gregale, changes the digest and is applied.
type DigestInput struct {
	Pairs  []secretimport.Pair
	Prefix string
	Only   []string
	Owned  []string
	// Target holds "KEY=fingerprint" for each owned key present in the
	// target, so a change made there out of band (a rollback, say) makes
	// the next run re-plan instead of skipping.
	Target []string
}

// Digest is a keyed fingerprint of in. It is keyed so the stored digest says
// nothing about the values, and every field is length-prefixed, so no two
// different inputs encode to the same bytes (a value may contain NUL).
func Digest(key []byte, in DigestInput) string {
	pairs := slices.Clone(in.Pairs)
	sort.SliceStable(pairs, func(i, j int) bool {
		if pairs[i].Key != pairs[j].Key {
			return pairs[i].Key < pairs[j].Key
		}
		return pairs[i].Value < pairs[j].Value
	})
	mac := hmac.New(sha256.New, key)
	field := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		_, _ = mac.Write(n[:])
		_, _ = mac.Write([]byte(s))
	}
	list := func(tag string, items []string) {
		field(tag)
		sorted := slices.Clone(items)
		sort.Strings(sorted)
		field(fmt.Sprint(len(sorted)))
		for _, s := range sorted {
			field(s)
		}
	}
	field("pairs")
	field(fmt.Sprint(len(pairs)))
	for _, p := range pairs {
		field(p.Key)
		field(p.Value)
	}
	field("prefix")
	field(in.Prefix)
	list("only", in.Only)
	list("owned", in.Owned)
	list("target", in.Target)
	return hex.EncodeToString(mac.Sum(nil))
}

// Package envconfig compares and lists a project environment's configuration
// versions (ADR-20261128195037 §1.6): the key-level diff used by environment
// diff, promotion and state views, and the version history behind
// `gregale environment env history`.
//
// adr: 20261128195037
package envconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Diff lists the keys that differ between two configuration documents,
// sorted by key; a missing or null document is empty.
func Diff(beforeRaw, afterRaw json.RawMessage) ([]api.ProjectEnvironmentConfigChange, error) {
	before, err := document(beforeRaw)
	if err != nil {
		return nil, err
	}
	after, err := document(afterRaw)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]struct{}, len(before)+len(after))
	for key := range before {
		keys[key] = struct{}{}
	}
	for key := range after {
		keys[key] = struct{}{}
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	changes := make([]api.ProjectEnvironmentConfigChange, 0, len(ordered))
	for _, key := range ordered {
		oldValue, hadBefore := before[key]
		newValue, hadAfter := after[key]
		if hadBefore && hadAfter && bytes.Equal(oldValue, newValue) {
			continue
		}
		change := api.ProjectEnvironmentConfigChange{Key: key, Before: oldValue, After: newValue}
		switch {
		case !hadBefore:
			change.Kind = "added"
		case !hadAfter:
			change.Kind = "removed"
		default:
			change.Kind = "changed"
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func document(raw json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DefaultLimit is how many versions a history lists without ?limit.
const DefaultLimit = api.ProjectEnvironmentConfigVersionsListDefault

// Limit parses ?limit: empty is DefaultLimit, otherwise 1 to
// api.ConfigRevisionsListMax.
func Limit(raw string) (int, *api.Problem) {
	if raw == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > api.ConfigRevisionsListMax {
		return 0, api.ErrValidation(fmt.Sprintf("limit must be between 1 and %d", api.ConfigRevisionsListMax))
	}
	return n, nil
}

// History turns versions, newest first, into what each version changed from
// the one before it. versions may hold one more than shown: that oldest one is
// only the base of the next one's diff. When versions holds no more than
// shown, the oldest is the environment's first and changes from empty.
func History(versions []state.ProjectEnvironmentConfig, shown int) ([]api.ProjectEnvironmentConfigVersion, error) {
	out := make([]api.ProjectEnvironmentConfigVersion, 0, min(shown, len(versions)))
	for i := 0; i < len(versions) && i < shown; i++ {
		var base json.RawMessage
		if i+1 < len(versions) {
			base = versions[i+1].Values
		}
		changes, err := Diff(base, versions[i].Values)
		if err != nil {
			return nil, err
		}
		out = append(out, api.ProjectEnvironmentConfigVersion{Version: versions[i].Version, ConfigHash: versions[i].ConfigHash,
			CreatedAt: versions[i].CreatedAt.UTC().Format(time.RFC3339Nano), Changes: changes})
	}
	return out, nil
}

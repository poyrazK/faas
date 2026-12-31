// Package triggerinput holds the rules a trigger request must pass before it
// reaches the store, and the problems the store's refusals become
// (ADR-20261231100000). Without them a value the triggers table refuses was
// answered as "Briefly at capacity", so clients retried a request that could
// never succeed.
package triggerinput

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// recordStates are the states a trigger record can be in.
var recordStates = []string{"pending", "claimed", "succeeded", "retry", "dead_letter", "superseded", "cancelled", "expired"}

// Slug checks the slug of a new trigger with the rule gregale.yaml has.
func Slug(slug string) *api.Problem {
	if slug == "" {
		return badRequest("slug is required for non-cron triggers")
	}
	if !slugPattern.MatchString(slug) {
		return badRequest(fmt.Sprintf("slug %q must start with a lowercase letter and hold only lowercase letters, digits and dashes, at most 63 characters", slug))
	}
	return nil
}

// Settings are the delivery settings of a create or update; nil leaves the
// default, or the stored value.
type Settings struct {
	BatchSizeMax, BatchWindowMs, MaxAttempts, PayloadMaxBytes *int
	BrokerPoisonStrategy                                      *string
}

// Validate checks the ranges the triggers table enforces, which gregale.yaml
// applies too. Plan caps are checked before, so they keep their own problem.
func (s Settings) Validate() *api.Problem {
	for _, f := range []struct {
		name     string
		value    *int
		min, max int
	}{
		{"batch_size_max", s.BatchSizeMax, 1, 5000},
		{"batch_window_ms", s.BatchWindowMs, 10, 600_000},
		{"max_attempts", s.MaxAttempts, 1, 25},
		{"payload_max_bytes", s.PayloadMaxBytes, 1024, 64 << 20},
	} {
		if f.value != nil && (*f.value < f.min || *f.value > f.max) {
			return badRequest(fmt.Sprintf("%s=%d is out of range [%d, %d]", f.name, *f.value, f.min, f.max))
		}
	}
	if p := s.BrokerPoisonStrategy; p != nil && *p != "" && *p != api.BrokerPoisonStrategyCommit && *p != "seek-to-offset" {
		return badRequest(fmt.Sprintf("broker_poison_strategy=%q must be commit or seek-to-offset", *p))
	}
	return nil
}

// Filter validates a filter and encodes it for the store. No filter, or one
// without clauses, encodes to nil: every record matches.
func Filter(kind api.TriggerKind, f *api.FilterCriteria) ([]byte, *api.Problem) {
	if f.IsEmpty() {
		return nil, nil
	}
	if kind == api.TriggerKindCron {
		return nil, badRequest("filter_criteria does not apply to kind=cron triggers")
	}
	if err := f.Validate(); err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, "trigger_invalid_config", "Invalid trigger filter", err.Error())
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return nil, badRequest("filter_criteria: " + err.Error())
	}
	return raw, nil
}

// FilterPatch is Filter for an update: nil leaves the stored filter, and a
// filter without clauses clears it.
func FilterPatch(kind api.TriggerKind, f *api.FilterCriteria) (*[]byte, *api.Problem) {
	if f == nil {
		return nil, nil
	}
	raw, problem := Filter(kind, f)
	if problem != nil {
		return nil, problem
	}
	if raw == nil {
		raw = []byte("{}")
	}
	return &raw, nil
}

// StoredFilter decodes a trigger's stored filter for a response; nil when it
// has none.
func StoredFilter(raw []byte) *api.FilterCriteria {
	var f api.FilterCriteria
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil || f.IsEmpty() {
		return nil
	}
	return &f
}

// RecordState checks the state a list of records is narrowed to.
func RecordState(raw string) *api.Problem {
	if raw == "" {
		return nil
	}
	for _, s := range recordStates {
		if raw == s {
			return nil
		}
	}
	return badRequest(fmt.Sprintf("state %q must be one of %v", raw, recordStates))
}

// StoreProblem is the answer for a store error the request caused, nil for any
// other: those stay a retryable failure.
func StoreProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Trigger conflicts with another one",
			"the app already has a trigger with this slug, or another enabled queue trigger that consumes the same source")
	case errors.Is(err, state.ErrInvalidArgument):
		return badRequest("the trigger holds a value that is not accepted; check its config")
	}
	return nil
}

func badRequest(detail string) *api.Problem {
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", detail)
}

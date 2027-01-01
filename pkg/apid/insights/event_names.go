package insights

import (
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
)

// EventNames checks a registration and returns its event names and property
// keys sorted, each once (ADR-20261231200000).
func EventNames(req api.RegisterInsightEventNamesRequest) (events, properties []string, err error) {
	if len(req.Events)+len(req.Properties) == 0 {
		return nil, nil, fmt.Errorf("%w: name at least one event or property", ErrInvalid)
	}
	if len(req.Events) > api.FlagEventNamesMaxPerEnvironment || len(req.Properties) > api.AnalyticsPropertyKeysMaxPerEnvironment {
		return nil, nil, fmt.Errorf("%w: at most %d events and %d properties", ErrInvalid,
			api.FlagEventNamesMaxPerEnvironment, api.AnalyticsPropertyKeysMaxPerEnvironment)
	}
	for _, name := range req.Events {
		if !flags.ValidEventName(name) {
			return nil, nil, fmt.Errorf("%w: event %q must start with a lowercase letter, then up to 63 of a-z 0-9 _ . -", ErrInvalid, name)
		}
		if strings.HasPrefix(name, "gregale.") {
			return nil, nil, fmt.Errorf("%w: event names starting gregale. are reserved", ErrInvalid)
		}
	}
	for _, key := range req.Properties {
		if !ValidPropertyKey(key) {
			return nil, nil, fmt.Errorf("%w: property %q must start with a lowercase letter, then up to 63 of a-z 0-9 _", ErrInvalid, key)
		}
	}
	return sortedOnce(req.Events), sortedOnce(req.Properties), nil
}

func sortedOnce(in []string) []string {
	out := append([]string{}, in...)
	slices.Sort(out)
	return slices.Compact(out)
}

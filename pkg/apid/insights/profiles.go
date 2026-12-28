package insights

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ApplyProfiles writes a batch's profile changes for one environment
// (ADR-20261220100138 §4): the properties its identities carry, then its
// profile sets, in order. identities are the batch's identities whose link
// holds (LinkIdentities' accepted ones): a refused link writes nothing.
// source is who sent them (state.AnalyticsSource*). An app or server key
// creates profiles; a browser key, which is public, only changes profiles
// that exist, so a page cannot fill the plan's bound with made-up users.
// maxProfiles is the plan's bound. Invalid changes are counted and skipped.
// It returns nil when the batch changed no profile.
func ApplyProfiles(ctx context.Context, store state.AnalyticsProfileStore, environmentID, source string, maxProfiles int64, identities []api.AnalyticsIdentify, sets []api.AnalyticsProfileSet, now time.Time) (*api.AnalyticsProfilesResult, error) {
	out := &api.AnalyticsProfilesResult{}
	updates := make([]state.AnalyticsProfileUpdate, 0, len(identities)+len(sets))
	for _, id := range identities {
		if len(id.Properties) == 0 {
			continue
		}
		if !ValidIdentity(id) || !validProfileChange(id.Properties, nil) {
			out.Invalid++
			continue
		}
		updates = append(updates, state.AnalyticsProfileUpdate{SubjectHash: state.AnalyticsSubjectHash(environmentID, id.Subject),
			Set: id.Properties, Create: source != state.AnalyticsSourceBrowser, At: now.UTC()})
	}
	for _, p := range sets {
		if !validIdentifier(p.Subject) || len(p.Properties)+len(p.Unset) == 0 || !validProfileChange(p.Properties, p.Unset) {
			out.Invalid++
			continue
		}
		updates = append(updates, state.AnalyticsProfileUpdate{SubjectHash: state.AnalyticsSubjectHash(environmentID, p.Subject),
			Set: p.Properties, Unset: p.Unset, Create: source != state.AnalyticsSourceBrowser, At: now.UTC()})
	}
	if len(updates) == 0 && out.Invalid == 0 {
		return nil, nil
	}
	res, err := store.ApplyAnalyticsProfiles(ctx, environmentID, updates, state.AnalyticsProfileLimits{MaxProfiles: maxProfiles,
		MaxProperties: api.AnalyticsProfilePropertiesMax, MaxKeys: api.AnalyticsProfileKeysPerEnvironment})
	if err != nil {
		return nil, err
	}
	out.Updated, out.UnknownSubject, out.Limit, out.DroppedKeys = res.Updated, res.Unknown, res.Limit, res.DroppedKeys
	return out, nil
}

// validProfileChange checks a change's keys and values as event properties
// are checked, and refuses NUL, which a jsonb value cannot hold. A change
// with any invalid one is dropped whole.
func validProfileChange(set map[string]string, unset []string) bool {
	if len(set) > api.AnalyticsProfilePropertiesMax || len(unset) > api.AnalyticsProfilePropertiesMax {
		return false
	}
	for k, v := range set {
		if !ValidPropertyKey(k) || !ValidProfileValue(v) {
			return false
		}
	}
	for _, k := range unset {
		if !ValidPropertyKey(k) {
			return false
		}
	}
	return true
}

// ValidProfileValue checks a profile value, stored or matched: at most
// AnalyticsPropertyValueMaxBytes of UTF-8 without NUL.
func ValidProfileValue(v string) bool {
	return len(v) <= api.AnalyticsPropertyValueMaxBytes && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

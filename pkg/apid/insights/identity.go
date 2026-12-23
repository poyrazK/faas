package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// LinkIdentities records a batch's identities for one environment
// (ADR-20261220100138 §1). source is who sent them (state.AnalyticsSource*):
// a browser link never re-points an anonymous identifier, an app or server
// link may. Invalid identities are counted and skipped. It also returns the
// identities whose link holds after the batch, for ApplyProfiles. It returns
// nil when the batch carried none.
func LinkIdentities(ctx context.Context, store state.AnalyticsIdentityStore, environmentID, source string, in []api.AnalyticsIdentify, now time.Time) (*api.AnalyticsIdentitiesResult, []api.AnalyticsIdentify, error) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	out := &api.AnalyticsIdentitiesResult{}
	links := make([]state.AnalyticsSubjectLink, 0, len(in))
	valid := make([]api.AnalyticsIdentify, 0, len(in))
	for _, id := range in {
		if !ValidIdentity(id) {
			out.Invalid++
			continue
		}
		valid = append(valid, id)
		links = append(links, state.AnalyticsSubjectLink{
			AnonymousHash: state.AnalyticsSubjectHash(environmentID, id.AnonymousID),
			SubjectHash:   state.AnalyticsSubjectHash(environmentID, id.Subject),
			Source:        source, At: now.UTC()})
	}
	res, err := store.LinkAnalyticsSubjects(ctx, environmentID, links, api.AnalyticsAnonymousIDsPerSubject)
	if err != nil {
		return nil, nil, err
	}
	out.Linked, out.Unchanged, out.Conflict, out.Limit = res.Linked, res.Unchanged, res.Conflict, res.Limit
	accepted := make([]api.AnalyticsIdentify, 0, len(valid))
	for i, ok := range res.Accepted {
		if ok {
			accepted = append(accepted, valid[i])
		}
	}
	return out, accepted, nil
}

// ValidIdentity checks both identifiers as event subjects are checked.
func ValidIdentity(id api.AnalyticsIdentify) bool {
	return validIdentifier(id.AnonymousID) && validIdentifier(id.Subject)
}

func validIdentifier(v string) bool {
	return len(v) <= api.AnalyticsSubjectMaxBytes && flags.ValidSubjectID(v)
}

package insights

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

var ErrTrendCohortChanged = errors.New("analytics cohort changed")

func liveAnalyticsCohort(ctx context.Context, store Store, environmentID, key string) (*state.AnalyticsCohort, error) {
	if key == "" {
		return nil, nil
	}
	if !flags.ValidKey(key) {
		return nil, invalid("choose a valid cohort key")
	}
	cohorts, ok := store.(state.AnalyticsCohortStore)
	if !ok {
		return nil, errors.New("analytics cohorts unavailable")
	}
	cohort, err := cohorts.GetAnalyticsCohort(ctx, environmentID, key)
	if errors.Is(err, state.ErrNotFound) {
		return nil, invalid("cohort %q is unavailable in this environment", key)
	}
	if err != nil {
		return nil, err
	}
	if cohort.RefreshError != "" {
		return nil, invalid("the last refresh for cohort %q failed. Refresh it from Cohorts and try again", key)
	}
	if cohort.RefreshedAt == nil {
		return nil, invalid("cohort %q is waiting for its first refresh", key)
	}
	return &cohort, nil
}

func liveAnalyticsCohortInfo(cohort *state.AnalyticsCohort) *api.InsightTrendCohort {
	return &api.InsightTrendCohort{
		Key: cohort.Key, Members: cohort.Members, Truncated: cohort.Truncated, RefreshedAt: *cohort.RefreshedAt,
	}
}

// Membership is replaced atomically with the refresh timestamp. Verify the
// timestamp after reading so counts and metadata come from the same refresh.
func checkLiveAnalyticsCohort(ctx context.Context, store Store, cohort *state.AnalyticsCohort) error {
	if cohort == nil {
		return nil
	}
	current, err := liveAnalyticsCohort(ctx, store, cohort.EnvironmentID, cohort.Key)
	if errors.Is(err, ErrInvalid) {
		return ErrTrendCohortChanged
	}
	if err != nil {
		return err
	}
	if current.ID != cohort.ID || !current.RefreshedAt.Equal(*cohort.RefreshedAt) {
		return ErrTrendCohortChanged
	}
	return nil
}

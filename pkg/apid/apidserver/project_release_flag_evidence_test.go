package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseFlagPublicationPageUsesPreviousVersionAcrossPages(t *testing.T) {
	at := time.Unix(1700000000, 0)
	version := func(n int64) state.FeatureFlagVersion {
		return state.FeatureFlagVersion{Bundle: flags.Bundle{Version: n}, CreatedAt: at.Add(time.Duration(n) * time.Second)}
	}
	baseline := version(1)
	high := int64(api.ProjectActivationInterveningPageSize + 2)
	var rows []state.FeatureFlagVersion
	for n := high; n > baseline.Version; n-- {
		rows = append(rows, version(n))
	}
	var page api.ProjectReleaseFlagPublicationPage
	fillProjectFlagPublicationPage(&page, baseline, rows, high, baseline.CreatedAt, rows[0].CreatedAt)
	last := page.Items[len(page.Items)-1]
	if page.Coverage != api.ProjectReleaseImpactComplete || len(page.Items) != api.ProjectActivationInterveningPageSize ||
		page.NextBefore != 3 || last.Version != 3 || last.Diff.Baseline.Version == nil || *last.Diff.Baseline.Version != 2 {
		t.Fatalf("first page = %+v", page)
	}
	page = api.ProjectReleaseFlagPublicationPage{}
	fillProjectFlagPublicationPage(&page, baseline, []state.FeatureFlagVersion{version(3)}, 4, baseline.CreatedAt, rows[0].CreatedAt)
	if page.Coverage != api.ProjectReleaseImpactPartial || len(page.Items) != 1 ||
		page.Items[0].Diff.Status != api.ReleaseDiffFeatureFlagsUnavailable {
		t.Fatalf("page with version gaps = %+v", page)
	}
}

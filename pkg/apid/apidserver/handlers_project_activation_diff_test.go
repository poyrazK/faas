package apidserver_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectActivationDiffReopensRollbackAcrossWorkloads(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, account := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "project-diffs"})
	if err != nil {
		t.Fatal(err)
	}
	var old, candidate []state.ProjectReleaseMember
	priorRevisions := map[string]int{}
	for _, slug := range []string{"api", "worker"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug, Status: state.AppActive,
			Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		for _, graph := range []*[]state.ProjectReleaseMember{&old, &candidate} {
			d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:project-diff",
				Kind: state.DeploymentKindImage, TrafficPercentExplicit: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			*graph = append(*graph, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: d.ID})
			priorRevisions[d.ID] = d.Revision
		}
	}
	publish := func(members []state.ProjectReleaseMember) state.ProjectReleaseSet {
		t.Helper()
		graph, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "production", 1800, members)
		if err != nil {
			t.Fatal(err)
		}
		return graph
	}
	first := publish(old)
	next := publish(candidate)
	restored := publish(old)
	base := "/v1/projects/" + project.Slug + "/environments/production/release-sets/activations"
	var page api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, base+"?limit=1", nil, &page); rec.Code != http.StatusOK ||
		len(page.Items) != 1 || page.NextBefore == "" || page.Items[0].ReleaseID != restored.ID {
		t.Fatalf("activation history = %d %s", rec.Code, rec.Body)
	}
	var older api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, base+"?limit=2&before="+url.QueryEscape(page.NextBefore), nil, &older); rec.Code != http.StatusOK ||
		len(older.Items) != 2 || older.Items[0].ReleaseID != next.ID || older.Items[1].ReleaseID != first.ID || older.NextBefore != "" {
		t.Fatalf("older activations = %d %s", rec.Code, rec.Body)
	}
	id := page.Items[0].ID
	var diff api.ProjectReleaseActivationDiff
	if rec := guardDo(t, e, http.MethodGet, base+"/"+id, nil, &diff); rec.Code != http.StatusOK ||
		diff.Membership != api.ProjectActivationMembershipComplete || diff.Activation.PreviousReleaseID != next.ID ||
		diff.Impact != nil || diff.ImpactTimeline != nil || diff.Activation.ID != id || len(diff.Workloads) != 2 || diff.UnchangedCount == nil || *diff.UnchangedCount != 0 {
		t.Fatalf("project activation diff = %d %s", rec.Code, rec.Body)
	}
	for i, row := range diff.Workloads {
		if row.Change != api.ReleaseDiffChanged || row.From == nil || row.To == nil || !row.DiffAvailable ||
			row.From.DeploymentID != candidate[i].DeploymentID || row.To.DeploymentID != old[i].DeploymentID ||
			row.To.Revision != priorRevisions[row.To.DeploymentID] {
			t.Fatalf("rollback workload %d = %+v", i, row)
		}
		var workload api.ReleaseDiff
		if rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+row.To.DeploymentID+"/diff?activation="+id, nil, &workload); rec.Code != http.StatusOK ||
			workload.From == nil || workload.From.DeploymentID != row.From.DeploymentID {
			t.Fatalf("linked workload diff = %d %s", rec.Code, rec.Body)
		}
	}
	if rec := guardDo(t, e, http.MethodGet, base+"?before=broken", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed cursor = %d %s", rec.Code, rec.Body)
	}
	if rec := guardDo(t, e, http.MethodGet, base+"/"+first.ID, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("release id used as activation = %d %s", rec.Code, rec.Body)
	}

	// Put the temporary API change on a later timeline page. Return-to-baseline
	// evidence has to cover the complete range on every page.
	for i := 0; i < api.ProjectActivationInterveningPageSize; i++ {
		publish(old)
	}
	target := publish([]state.ProjectReleaseMember{old[0], candidate[1]})
	var newest api.ProjectReleaseActivationPage
	if rec := guardDo(t, e, http.MethodGet, base+"?limit=1", nil, &newest); rec.Code != http.StatusOK ||
		len(newest.Items) != 1 || newest.Items[0].ReleaseID != target.ID {
		t.Fatalf("target history = %d %s", rec.Code, rec.Body)
	}
	baselineID, targetID := older.Items[1].ID, newest.Items[0].ID
	pair := base + "/" + targetID + "?against_activation=" + baselineID
	var net api.ProjectReleaseActivationDiff
	if rec := guardDo(t, e, http.MethodGet, pair, nil, &net); rec.Code != http.StatusOK ||
		net.AgainstActivation == nil || net.AgainstActivation.ID != baselineID || net.Activation.ID != targetID ||
		net.Membership != api.ProjectActivationMembershipComplete || len(net.Workloads) != 1 || len(net.RestoredWorkloads) != 1 ||
		net.RestoredWorkloads[0].AppSlug != "api" || net.RestoredWorkloads[0].Release.DeploymentID != old[0].DeploymentID ||
		net.UnchangedCount == nil || *net.UnchangedCount != 1 ||
		net.Intervening == nil || len(net.Intervening.Items) != api.ProjectActivationInterveningPageSize || net.Intervening.NextBefore == "" {
		t.Fatalf("activation pair = %d %s", rec.Code, rec.Body)
	}
	worker := net.Workloads[0]
	if worker.AppSlug != "worker" || !worker.DiffAvailable || worker.From == nil || worker.To == nil ||
		worker.From.DeploymentID != old[1].DeploymentID || worker.To.DeploymentID != candidate[1].DeploymentID {
		t.Fatalf("net worker change = %+v", worker)
	}
	var workload api.ReleaseDiff
	if rec := guardDo(t, e, http.MethodGet, "/v1/deployments/"+worker.To.DeploymentID+"/diff?against="+worker.From.DeploymentID, nil, &workload); rec.Code != http.StatusOK ||
		workload.From == nil || workload.From.DeploymentID != worker.From.DeploymentID {
		t.Fatalf("exact workload pair = %d %s", rec.Code, rec.Body)
	}
	for i, side := range []*api.ReleaseDiffActivationSide{worker.From, worker.To} {
		docs := []string{
			`{"openapi":"3.1.0","paths":{"/legacy":{"get":{"responses":{"204":{"description":"ok"}}}}}}`,
			`{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"204":{"description":"ok"}}}}}}`,
		}
		if err := store.UpsertDeploymentOpenAPIDoc(ctx, side.DeploymentID, account.ID, worker.AppID, []byte(docs[i]), state.OpenAPIDocSourceManualUpload, false); err != nil {
			t.Fatal(err)
		}
	}
	review := func() *api.ProjectReleaseActivationImpact {
		t.Helper()
		var result api.ProjectReleaseActivationDiff
		if rec := guardDo(t, e, http.MethodGet, pair+"&impact=true", nil, &result); rec.Code != http.StatusOK ||
			result.Impact == nil || len(result.Impact.Workloads) != 1 || result.Impact.Workloads[0].AppID != worker.AppID {
			t.Fatalf("impact review = %d %s", rec.Code, rec.Body)
		}
		return result.Impact
	}
	impact := review()
	if row := impact.Workloads[0]; impact.FindingCount != 1 || impact.Coverage != api.ProjectReleaseImpactPartial ||
		row.Coverage.APIContract != api.ProjectReleaseImpactComplete || row.Coverage.RuntimePostgres != api.ProjectReleaseImpactUnavailable ||
		row.Coverage.ReleaseTask != api.ProjectReleaseImpactNotApplicable || row.APIBreakingCount != 1 || len(row.APIBreaking) != 1 ||
		row.APIBreaking[0].Method != "GET" || row.APIBreaking[0].Path != "/legacy" {
		t.Fatalf("impact = %+v, workload = %+v", impact, row)
	}
	for i, member := range []state.ProjectReleaseMember{old[0], candidate[0]} {
		docs := []string{
			`{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"204":{"description":"ok"}}}}}}`,
			`{"openapi":"3.1.0","paths":{"/orders":{"post":{"responses":{"204":{"description":"ok"}}}}}}`,
		}
		if err := store.UpsertDeploymentOpenAPIDoc(ctx, member.DeploymentID, account.ID, member.AppID, []byte(docs[i]), state.OpenAPIDocSourceManualUpload, false); err != nil {
			t.Fatal(err)
		}
	}
	readTimeline := func(path string) api.ProjectReleaseActivationDiff {
		t.Helper()
		var result api.ProjectReleaseActivationDiff
		if rec := guardDo(t, e, http.MethodGet, path+"&impact_timeline=true", nil, &result); rec.Code != http.StatusOK || result.ImpactTimeline == nil {
			t.Fatalf("impact timeline = %d %s", rec.Code, rec.Body)
		}
		return result
	}
	reverted := readTimeline(base + "/" + id + "?against_activation=" + baselineID + "&impact=true")
	timeline := reverted.ImpactTimeline
	if reverted.Impact == nil || reverted.Impact.FindingCount != 0 || len(reverted.Workloads) != 0 ||
		timeline.BaselineMembership != api.ProjectReleaseImpactComplete || len(timeline.Items) != 2 ||
		timeline.Items[0].Activation.ID != id || len(timeline.Items[0].RestoredWorkloads) != 2 ||
		timeline.Items[0].RestoredWorkloads[0].Release.DeploymentID != old[0].DeploymentID ||
		timeline.Items[1].Activation.ID != older.Items[0].ID || timeline.Items[1].Workloads[0].From.DeploymentID != old[0].DeploymentID ||
		timeline.Items[1].Workloads[0].To.DeploymentID != candidate[0].DeploymentID || timeline.Items[1].Impact.FindingCount != 2 {
		t.Fatalf("temporary changes = endpoint %+v, timeline %+v", reverted.Impact, timeline)
	}
	breaks := timeline.Items[1].Impact.Workloads[0].APIBreaking
	if len(breaks) != 1 || breaks[0].Method != "GET" || breaks[0].Path != "/orders" {
		t.Fatalf("introducing activation breaks = %+v", breaks)
	}
	firstPage := readTimeline(pair).ImpactTimeline
	if len(firstPage.Items) != api.ProjectActivationInterveningPageSize+1 || firstPage.Items[0].Activation.ID != targetID ||
		firstPage.NextBefore != net.Intervening.NextBefore {
		t.Fatalf("first impact page = %+v", firstPage)
	}
	reviewOlder := func() *api.ProjectReleaseImpactTimeline {
		return readTimeline(pair + "&intervening_before=" + url.QueryEscape(firstPage.NextBefore)).ImpactTimeline
	}
	olderPage := reviewOlder()
	if olderPage.NextBefore != "" || len(olderPage.Items) != 2 || olderPage.Items[0].Activation.ID != id ||
		olderPage.Items[1].Activation.ID != older.Items[0].ID || olderPage.Items[1].Impact.FindingCount != 2 {
		t.Fatalf("older impact page = %+v", olderPage)
	}
	var last api.ProjectReleaseActivationDiff
	if rec := guardDo(t, e, http.MethodGet, pair+"&intervening_before="+url.QueryEscape(net.Intervening.NextBefore), nil, &last); rec.Code != http.StatusOK ||
		last.Intervening == nil || last.Intervening.NextBefore != "" || len(last.Intervening.Items) != 2 ||
		last.Intervening.Items[0].ID != id || last.Intervening.Items[1].ID != older.Items[0].ID || len(last.RestoredWorkloads) != 1 {
		t.Fatalf("paged activation pair = %d %s", rec.Code, rec.Body)
	}
	if err := store.UpdateDeploymentStatus(ctx, worker.From.DeploymentID, state.DeploySuperseded, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.ClearDeployment(ctx, worker.From.DeploymentID, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := guardDo(t, e, http.MethodGet, pair, nil, &net); rec.Code != http.StatusOK ||
		len(net.Workloads) != 1 || net.Workloads[0].DiffAvailable || net.Workloads[0].From == nil ||
		net.Workloads[0].From.Revision != priorRevisions[worker.From.DeploymentID] {
		t.Fatalf("pruned baseline deployment = %d %s", rec.Code, rec.Body)
	}
	impact = review()
	if row := impact.Workloads[0]; impact.FindingCount != 0 || impact.Coverage != api.ProjectReleaseImpactUnavailable ||
		row.Coverage.APIContract != api.ProjectReleaseImpactUnavailable || row.Coverage.ReleaseTask != api.ProjectReleaseImpactNotApplicable {
		t.Fatalf("pruned impact = %+v, workload = %+v", impact, row)
	}
	olderPage = reviewOlder()
	if len(olderPage.Items) != 2 || olderPage.Items[1].Impact.FindingCount != 1 ||
		olderPage.Items[1].Impact.Workloads[1].Coverage.APIContract != api.ProjectReleaseImpactUnavailable {
		t.Fatalf("partially pruned timeline = %+v", olderPage)
	}
	for _, path := range []string{
		pair + "&impact_timeline=bogus",
		base + "/" + targetID + "?impact_timeline=true",
		pair + "&impact=bogus",
		base + "/" + baselineID + "?against_activation=" + targetID,
		base + "/" + targetID + "?against_activation=" + targetID,
		pair + "&intervening_before=broken",
		base + "/" + targetID + "?intervening_before=broken",
	} {
		if rec := guardDo(t, e, http.MethodGet, path, nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid activation pair accepted for %s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

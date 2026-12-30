package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// directPromotion is a project with two services live in staging and qa.
type directPromotion struct {
	t       *testing.T
	store   *state.MemStore
	acct    state.Account
	project state.Project
	apps    []state.App
	source  []state.Deployment
	target  []state.Deployment
	call    func(handler, method, path string, promotionID, key string, body any) *httptest.ResponseRecorder
}

func newDirectPromotion(t *testing.T) *directPromotion {
	t.Helper()
	srv, store, acct, project, first := apidserver.NewProjectLifecycleFixture(t)
	ctx := t.Context()
	f := &directPromotion{t: t, store: store, acct: acct, project: project}
	second, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-second", WorkloadName: "second", Type: state.AppTypeApp, RAMMB: 256, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	f.apps = []state.App{first, second}
	for _, slug := range []string{"staging", "qa"} {
		if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	for _, app := range f.apps {
		f.source = append(f.source, f.live(app, "staging", "new-"+app.Slug, ""))
		f.target = append(f.target, f.live(app, "qa", "old-"+app.Slug, ""))
	}
	f.call = func(handler, method, path, promotionID, key string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			if raw, err = json.Marshal(body); err != nil {
				t.Fatal(err)
			}
		}
		req, rec := apidserver.ProjectRequest(method, path, project.Slug, raw)
		req.SetPathValue("environment", "qa")
		req.SetPathValue("promotion", promotionID)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		switch handler {
		case "preview":
			srv.PreviewProjectEnvironmentPromotion(rec, req, acct)
		case "promote":
			// The client goes away as the promotion starts.
			gone, cancel := context.WithCancel(req.Context())
			cancel()
			srv.PromoteProjectEnvironment(rec, req.WithContext(gone), acct)
		case "resume":
			srv.ResumeProjectEnvironmentPromotion(rec, req, acct)
		case "rollback":
			srv.RollbackProjectEnvironmentPromotion(rec, req, acct)
		}
		return rec
	}
	return f
}

func (f *directPromotion) live(app state.App, scope, revision, reason string) state.Deployment {
	f.t.Helper()
	ctx := f.t.Context()
	d, err := f.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, SourceSHA256: revision, Reason: reason, Status: state.DeployPending})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.SetDeploymentRootfs(ctx, d.ID, "/rootfs/"+revision, "apps/"+revision+".ext4", 42); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.MarkDeploymentLive(ctx, d.ID); err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *directPromotion) preview() api.ProjectEnvironmentPromotionPreviewResponse {
	f.t.Helper()
	rec := f.call("preview", http.MethodGet, "/v1/projects/shop/environments/qa/promotion-preview?from=staging", "", "", nil)
	var preview api.ProjectEnvironmentPromotionPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || rec.Code != http.StatusOK {
		f.t.Fatalf("preview %d %s: %v", rec.Code, rec.Body, err)
	}
	return preview
}

func (f *directPromotion) promote(preview api.ProjectEnvironmentPromotionPreviewResponse, key string, skip bool) *httptest.ResponseRecorder {
	return f.call("promote", http.MethodPost, "/v1/projects/shop/environments/qa/promote", "", key,
		api.PromoteProjectEnvironmentRequest{FromEnvironment: "staging", PromotionToken: preview.PromotionToken, SkipReleaseCommand: skip})
}

// interrupt records a promotion that put only the first service live.
func (f *directPromotion) interrupt(preview api.ProjectEnvironmentPromotionPreviewResponse, key string, age time.Duration) (string, state.Deployment) {
	f.t.Helper()
	const id = "0123456789abcdef0123456789abcdef"
	candidate := f.live(f.apps[0], "qa", "new-"+f.apps[0].Slug, apidserver.ProjectEnvironmentPromotionDeploymentReason(id))
	workloads := make([]state.ProjectEnvironmentPromotionWorkload, len(f.apps))
	for i, app := range f.apps {
		workloads[i] = state.ProjectEnvironmentPromotionWorkload{WorkloadSlug: app.Slug, WorkloadName: app.WorkloadName, SourceDeploymentID: f.source[i].ID,
			PreviousTargetDeploymentID: f.target[i].ID, PreviousTargetTrafficPercent: 100, Status: "pending"}
	}
	workloads[0].Status, workloads[0].TargetDeploymentID = "promoted", candidate.ID
	f.store.SetClockForTest(func() time.Time { return time.Now().Add(-age) })
	defer f.store.SetClockForTest(time.Now)
	if _, _, err := f.store.CreateProjectEnvironmentPromotion(f.t.Context(), state.ProjectEnvironmentPromotion{ID: id, AccountID: f.acct.ID, ProjectID: f.project.ID,
		ProjectSlug: f.project.Slug, FromEnvironment: "staging", ToEnvironment: "qa", PromotionHash: preview.PromotionHash, IdempotencyKey: key, Status: "running"}, workloads); err != nil {
		f.t.Fatal(err)
	}
	return id, candidate
}

func (f *directPromotion) serving(app state.App) state.Deployment {
	f.t.Helper()
	d, err := f.store.LiveDeploymentForScope(f.t.Context(), app.ID, "qa")
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func TestDirectPromotionResumesAfterTheFirstService(t *testing.T) {
	f := newDirectPromotion(t)
	preview := f.preview()
	_, candidate := f.interrupt(preview, "resume", time.Hour)
	if rec := f.promote(preview, "resume", false); rec.Code != http.StatusOK {
		t.Fatalf("resume answered %d %s", rec.Code, rec.Body)
	}
	if got := f.serving(f.apps[0]); got.ID != candidate.ID {
		t.Fatalf("resume deployed the first service again: %+v", got)
	}
	if got := f.serving(f.apps[1]); got.SourceSHA256 != f.source[1].SourceSHA256 {
		t.Fatalf("resume left the second service on %s", got.SourceSHA256)
	}
}

func (f *directPromotion) resume(id string) *httptest.ResponseRecorder {
	return f.call("resume", http.MethodPost, "/v1/projects/shop/environments/qa/promotions/"+id+"/resume", id, "again", nil)
}

func TestInterruptedPromotionResumesFromItsRecord(t *testing.T) {
	f := newDirectPromotion(t)
	id, candidate := f.interrupt(f.preview(), "lost", time.Hour)
	if next := f.preview(); !strings.Contains(strings.Join(next.BlockingReasons, " "), "environment resume shop "+id+" --to qa") {
		t.Fatalf("a new promotion does not name the resume command: %+v", next.BlockingReasons)
	}
	for range 2 { // the second answers from the finished record
		rec := f.resume(id)
		var out api.ProjectEnvironmentPromotionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || out.Status != "succeeded" || out.PromotionID != id {
			t.Fatalf("resume answered %d %s", rec.Code, rec.Body)
		}
	}
	if got := f.serving(f.apps[0]); got.ID != candidate.ID {
		t.Fatalf("resume deployed the first service again: %+v", got)
	}
	if got := f.serving(f.apps[1]); got.SourceSHA256 != f.source[1].SourceSHA256 {
		t.Fatalf("resume left the second service on %s", got.SourceSHA256)
	}
	if rec := f.resume("ffffffffffffffffffffffffffffffff"); rec.Code != http.StatusNotFound {
		t.Fatalf("resume of an unknown promotion answered %d", rec.Code)
	}
}

func TestResumeRefusesAChangedOrBusyPromotion(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		age        time.Duration
		change     func(*directPromotion)
	}{
		{"still running", "still running", 0, func(*directPromotion) {}},
		{"new source release", "stale", time.Hour, func(f *directPromotion) { f.live(f.apps[1], "staging", "newer", "") }},
		{"new target release", "stale", time.Hour, func(f *directPromotion) { f.live(f.apps[1], "qa", "hotfix", "") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newDirectPromotion(t)
			id, _ := f.interrupt(f.preview(), "lost", tt.age)
			tt.change(f)
			before := f.serving(f.apps[1])
			if rec := f.resume(id); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tt.want) {
				t.Fatalf("resume answered %d %s", rec.Code, rec.Body)
			}
			if got := f.serving(f.apps[1]); got.ID != before.ID {
				t.Fatalf("a refused resume changed the target: %+v", got)
			}
		})
	}
}

func TestInterruptedPromotionRollsBackAndCannotResume(t *testing.T) {
	f := newDirectPromotion(t)
	preview := f.preview()
	id, _ := f.interrupt(preview, "stuck", time.Hour)
	if next := f.preview(); next.CanPromote || !strings.Contains(strings.Join(next.BlockingReasons, " "), "environment rollback shop "+id) {
		t.Fatalf("a new promotion is not told about the unfinished one: %+v", next.BlockingReasons)
	}
	rec := f.call("rollback", http.MethodPost, "/v1/projects/shop/environments/qa/promotions/"+id+"/rollback", id, "undo", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback answered %d %s", rec.Code, rec.Body)
	}
	for i, app := range f.apps {
		if got := f.serving(app); got.SourceSHA256 != f.target[i].SourceSHA256 {
			t.Fatalf("%s serves %s after the rollback", app.Slug, got.SourceSHA256)
		}
	}
	if rec := f.resume(id); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rolled back") {
		t.Fatalf("resume from the record after rollback answered %d %s", rec.Code, rec.Body)
	}
	if rec := f.promote(preview, "stuck", false); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rolled back") {
		t.Fatalf("resume after rollback answered %d %s", rec.Code, rec.Body)
	}
}

func TestRunningPromotionIsNotCalledInterrupted(t *testing.T) {
	f := newDirectPromotion(t)
	id, _ := f.interrupt(f.preview(), "busy", 0)
	if next := strings.Join(f.preview().BlockingReasons, " "); !strings.Contains(next, "still running") || strings.Contains(next, "roll it back") {
		t.Fatalf("a preview during a promotion says %q", next)
	}
	rec := f.call("rollback", http.MethodPost, "/v1/projects/shop/environments/qa/promotions/"+id+"/rollback", id, "undo", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "still running") {
		t.Fatalf("rollback of a running promotion answered %d %s", rec.Code, rec.Body)
	}
}

func TestPromotionBlockedByATargetSplit(t *testing.T) {
	f := newDirectPromotion(t)
	if _, err := f.store.CreateDeployment(t.Context(), state.Deployment{AppID: f.apps[0].ID, Scope: "qa", SourceSHA256: "canary", Status: state.DeployLive,
		TrafficPercent: 10, TrafficPercentExplicit: true, CanaryStep: 1, CanaryTotalSteps: 3}); err != nil {
		t.Fatal(err)
	}
	if preview := f.preview(); preview.CanPromote || !strings.Contains(strings.Join(preview.BlockingReasons, " "), "rollout in progress in qa") {
		t.Fatalf("promotion over a canary: %+v", preview.BlockingReasons)
	}
}

func TestPromotionRefusesToSkipAReleaseCommand(t *testing.T) {
	f := newDirectPromotion(t)
	d, err := f.store.CreateDeployment(t.Context(), state.Deployment{AppID: f.apps[1].ID, Scope: "staging", SourceSHA256: "migrating", Status: state.DeployPending, ReleaseCommand: []string{"migrate"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetDeploymentRootfs(t.Context(), d.ID, "/rootfs/m", "apps/m.ext4", 42); err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDeploymentLive(t.Context(), d.ID); err != nil {
		t.Fatal(err)
	}
	preview := f.preview()
	if !preview.CanPromote || strings.Join(preview.SkippedReleaseCommands, ",") != f.apps[1].Slug {
		t.Fatalf("preview = %+v", preview)
	}
	if rec := f.promote(preview, "refused", false); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "release command") {
		t.Fatalf("promotion answered %d %s", rec.Code, rec.Body)
	}
	if rec := f.promote(preview, "accepted", true); rec.Code != http.StatusOK {
		t.Fatalf("accepted promotion answered %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyAPersonRemovesEnvironmentProtection(t *testing.T) {
	srv, store, acct, project, _ := apidserver.NewProjectLifecycleFixture(t)
	ctx := t.Context()
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "qa", Protected: true}); err != nil {
		t.Fatal(err)
	}
	patch := func(key *state.APIKey, protected string) int {
		req, rec := apidserver.ProjectRequest(http.MethodPatch, "/v1/projects/shop/environments/qa", "shop", []byte(`{"protected":`+protected+`}`))
		req.SetPathValue("environment", "qa")
		srv.UpdateProjectEnvironment(rec, req.WithContext(authmw.WithPrincipal(ctx, acct, key, nil)), acct)
		return rec.Code
	}
	ci := &state.APIKey{Label: "ci", Scopes: []string{api.ScopeAdmin}}
	if code := patch(ci, "false"); code != http.StatusForbidden {
		t.Fatalf("an API key removed the protection: %d", code)
	}
	if code := patch(ci, "true"); code != http.StatusOK {
		t.Fatalf("an API key could not keep the protection on: %d", code)
	}
	if code := patch(&state.APIKey{Label: "cli-login"}, "false"); code != http.StatusOK {
		t.Fatalf("a signed-in person could not remove the protection: %d", code)
	}
	if code := patch(ci, "false"); code != http.StatusOK {
		t.Fatalf("turning off protection that is already off: %d", code)
	}
}

func TestEnvironmentDeletionPlanNamesClonedBuckets(t *testing.T) {
	srv, store, acct, project, app := apidserver.NewProjectLifecycleFixture(t)
	if _, err := store.CreateProjectEnvironment(t.Context(), state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "qa"}); err != nil {
		t.Fatal(err)
	}
	bucket := func(id, name, scope, clonedFrom string) {
		if _, err := store.ReserveObjectBucket(t.Context(), state.ObjectBucket{ID: id, AccountID: acct.ID, AppID: app.ID, Name: name, Scope: scope, Region: "local",
			BackendID: "test", BackendFingerprint: "test", PhysicalName: "gregale-" + strings.ReplaceAll(id, "-", ""), EnvironmentCloneSourceBucketID: clonedFrom}, 10); err != nil {
			t.Fatal(err)
		}
	}
	source := uuid.NewString()
	bucket(source, "assets", "production", "")
	get := func(query string) api.ProjectEnvironmentResponse {
		req, rec := apidserver.ProjectRequest(http.MethodGet, "/v1/projects/shop/environments/qa"+query, "shop", nil)
		req.SetPathValue("environment", "qa")
		srv.GetProjectEnvironment(rec, req, acct)
		var out api.ProjectEnvironmentResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d %s %v", query, rec.Code, rec.Body, err)
		}
		return out
	}
	if got := get(""); got.Deletion != nil {
		t.Fatalf("plain read returned a deletion plan: %+v", got.Deletion)
	}
	if got := get("?include=deletion"); got.Deletion == nil || len(got.Deletion.Databases)+len(got.Deletion.Buckets) != 0 {
		t.Fatalf("deletion plan of an empty environment = %+v", got.Deletion)
	}
	bucket(uuid.NewString(), "assets-copy", "qa", source)
	bucket(uuid.NewString(), "own", "qa", "")
	if got := get("?include=deletion").Deletion; got == nil || len(got.Buckets) != 1 || got.Buckets[0].Name != "assets-copy" {
		t.Fatalf("deletion plan = %+v, want only the copied bucket", got)
	}
}

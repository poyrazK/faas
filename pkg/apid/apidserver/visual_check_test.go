package apidserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/visualcheck"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// adr: 20261229210000

type visualFixture struct {
	approvalFixture
	store state.VisualCheckStore
	files storage.StorageBackend
}

// newVisualFixture holds changed releases of an app, then starts a canary.
func newVisualFixture(ctx context.Context, t *testing.T, slug string) visualFixture {
	t.Helper()
	t.Setenv(hostidentity.EnvDeployDomain, "deploy.example.com")
	e := apidserver.Setup(t, api.PlanPro)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	apidserver.SetVisualCheckFiles(e, files)
	store := *e.Store()
	app, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: slug})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:prior"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, prior.ID); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPut, "/v1/apps/"+slug+"/visual-check", api.SetVisualCheckRequest{Paths: []string{"/"}, Hold: true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("turn on = %d %s", rec.Code, rec.Body)
	}
	canary, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:canary", RootfsKey: "rootfs/canary",
		CanaryPreset: "balanced", CanaryTotalSteps: 4, RolloutState: "pending", TrafficPercent: 1, CreatedAt: time.Now().UTC().Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, canary.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentCanaryState(ctx, canary.ID, "balanced", 0, 4, time.Now().Add(-time.Hour), "rolling_out"); err != nil {
		t.Fatal(err)
	}
	return visualFixture{approvalFixture{e: e, app: app, prior: prior, canary: canary}, store, files}
}

// finish records the canary's check with this state.
func (f visualFixture) finish(ctx context.Context, t *testing.T, result string, pages ...api.VisualCheckPage) state.ReleaseVisualCheck {
	t.Helper()
	now := time.Now().Add(2 * time.Second)
	if n, err := f.store.RecordReleaseVisualChecks(ctx, now, now.Add(-time.Hour), 5); err != nil || n != 1 {
		t.Fatalf("recorded %d checks, %v", n, err)
	}
	claimed, err := f.store.ClaimReleaseVisualChecks(ctx, now, now.Add(time.Minute), 5, nil)
	if err != nil || len(claimed) != 1 || claimed[0].DeploymentID != f.canary.ID || claimed[0].BaseDeploymentID != f.prior.ID {
		t.Fatalf("claimed %+v, %v", claimed, err)
	}
	c := claimed[0]
	c.State, c.Pages = result, pages
	if err := f.store.FinishReleaseVisualCheck(ctx, c, now); err != nil {
		t.Fatal(err)
	}
	return c
}

func (f visualFixture) refused(t *testing.T, want string) {
	t.Helper()
	id := f.canary.ID
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodPost, "/v1/deployments/"+id+"/canary/advance", api.AdvanceCanaryRequest{}, nil), http.StatusConflict, want)
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodPatch, "/v1/deployments/"+id+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 50}, nil), http.StatusConflict, want)
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodPost, "/v1/deployments/"+id+"/promote", map[string]any{}, nil), http.StatusConflict, want)
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/rollouts/recover", api.RecoverRolloutRequest{Action: "advance", Reason: "skip"}, nil), http.StatusConflict, want)
}

func TestVisualCheckHoldsAChangedRelease(t *testing.T) {
	ctx := context.Background()
	f := newVisualFixture(ctx, t, "visual-hold")
	path := "/v1/deployments/" + f.canary.ID + "/visual-check"

	// The hold applies before the check has run, on every path to traffic.
	f.refused(t, api.CodeVisualCheckRequired)
	client := f.worker(ctx, t)
	if _, err := client.AdvanceCanaryWithDecision(ctx, f.canary.ID, 0, healthyAdvance(f.prior.ID)); problemCodeOf(err) != api.CodeVisualCheckRequired {
		t.Fatalf("worker advance err = %v", err)
	}
	if hold := f.deployment(t).RolloutHold; hold == nil || hold.Rule != api.RolloutRuleHoldVisualCheck {
		t.Fatalf("rollout_hold = %+v", hold)
	}

	c := f.finish(ctx, t, api.VisualCheckChanged, api.VisualCheckPage{Path: "/", State: api.VisualCheckChanged, Pictures: []string{"after"}})
	f.refused(t, api.CodeVisualCheckRequired)
	if err := f.files.Put(ctx, visualcheck.PictureKey(c.AccountID, c.DeploymentID, 1, "after"), strings.NewReader("jpeg")); err != nil {
		t.Fatal(err)
	}
	rec := f.e.Do(t, http.MethodGet, path+"/pages/1/after", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "jpeg" || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("picture = %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
	for _, missing := range []string{"/pages/2/after", "/pages/0/after", "/pages/1/before", "/pages/x/after"} {
		if rec := f.e.Do(t, http.MethodGet, path+missing, nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", missing, rec.Code)
		}
	}
	var got api.VisualCheck
	if rec := guardDo(t, f.e, http.MethodGet, path, nil, &got); rec.Code != http.StatusOK || !got.Holding || got.State != api.VisualCheckChanged {
		t.Fatalf("check = %d %+v", rec.Code, got)
	}

	if rec := guardDo(t, f.e, http.MethodPost, path+"/accept", api.AcceptVisualCheckRequest{Comment: "new header"}, &got); rec.Code != http.StatusOK ||
		got.Holding || got.AcceptedBy == "" || got.AcceptComment != "new header" {
		t.Fatalf("accept = %d %+v", rec.Code, got)
	}
	if out, err := client.AdvanceCanaryWithDecision(ctx, f.canary.ID, 0, healthyAdvance(f.prior.ID)); err != nil || out.Deployment.CanaryStep != 1 {
		t.Fatalf("worker advance after accepting = %+v, %v", out.Deployment, err)
	}
}

func TestVisualCheckLetsAnUnchangedReleaseGoOn(t *testing.T) {
	ctx := context.Background()
	f := newVisualFixture(ctx, t, "visual-same")
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodGet, "/v1/deployments/"+f.canary.ID+"/visual-check", nil, nil), http.StatusNotFound, api.CodeNotFound)
	f.finish(ctx, t, api.VisualCheckUnchanged)
	if out, err := f.worker(ctx, t).AdvanceCanaryWithDecision(ctx, f.canary.ID, 0, healthyAdvance(f.prior.ID)); err != nil || out.Deployment.CanaryStep != 1 {
		t.Fatalf("worker advance = %+v, %v", out.Deployment, err)
	}
}

// A release nothing will ever check must not wait.
func TestVisualCheckHoldEndsWhenTheCheckCannotRun(t *testing.T) {
	ctx := context.Background()
	for name, stop := range map[string]func(t *testing.T, f visualFixture){
		"turned off": func(t *testing.T, f visualFixture) {
			if rec := f.e.Do(t, http.MethodDelete, "/v1/apps/"+f.app.Slug+"/visual-check", nil, nil); rec.Code != http.StatusNoContent {
				t.Fatalf("turn off = %d", rec.Code)
			}
		},
		"no hold": func(t *testing.T, f visualFixture) {
			if rec := f.e.Do(t, http.MethodPut, "/v1/apps/"+f.app.Slug+"/visual-check", api.SetVisualCheckRequest{Paths: []string{"/"}}, nil); rec.Code != http.StatusOK {
				t.Fatalf("no hold = %d %s", rec.Code, rec.Body)
			}
		},
		"needs a key": func(t *testing.T, f visualFixture) {
			require := true
			if _, err := (*f.e.Store()).UpdateApp(ctx, f.app.ID, state.UpdateAppParams{RequireAuthn: &require, SetRequireAuthn: true}); err != nil {
				t.Fatal(err)
			}
		},
		"no browser": func(t *testing.T, f visualFixture) { apidserver.SetVisualCheckFiles(f.e, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newVisualFixture(ctx, t, "visual-off")
			stop(t, f)
			app, err := (*f.e.Store()).AppByID(ctx, f.app.ID)
			if err != nil {
				t.Fatal(err)
			}
			if p := (*f.e.S()).ApprovalTrafficProblemForTest(ctx, app, f.canary); p != nil {
				t.Fatalf("still held: %+v", p)
			}
		})
	}
}

func TestVisualCheckSettingsAreValidated(t *testing.T) {
	ctx := context.Background()
	f := newVisualFixture(ctx, t, "visual-settings")
	path := "/v1/apps/visual-settings/visual-check"
	bad := -1.0
	for name, req := range map[string]api.SetVisualCheckRequest{
		"no page": {}, "another site": {Paths: []string{"https://evil.example/"}}, "a host": {Paths: []string{"//evil.example/"}},
		"twice": {Paths: []string{"/", "/"}}, "six pages": {Paths: []string{"/1", "/2", "/3", "/4", "/5", "/6"}},
		"narrow": {Paths: []string{"/"}, Width: 10}, "negative": {Paths: []string{"/"}, MaxDifferencePercent: &bad},
	} {
		if rec := f.e.Do(t, http.MethodPut, path, req, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if _, err := (*f.e.Store()).CreateApp(ctx, state.App{AccountID: (*f.e.Acct()).ID, Slug: "visual-instant",
		Manifest: state.AppManifest{ReleasePolicy: api.ReleasePolicyImmediate}}); err != nil {
		t.Fatal(err)
	}
	instant := "/v1/apps/visual-instant/visual-check"
	apidserver.AssertProblem(t, f.e.Do(t, http.MethodPut, instant, api.SetVisualCheckRequest{Paths: []string{"/"}, Hold: true}, nil), http.StatusConflict, api.CodeConflict)
	var got api.VisualCheckSettings
	if rec := guardDo(t, f.e, http.MethodPut, instant, api.SetVisualCheckRequest{Paths: []string{"/"}}, &got); rec.Code != http.StatusOK || !got.Enabled || got.Hold ||
		got.Width != api.VisualCheckWidthDefault || got.MaxDifferencePercent != 0.02 {
		t.Fatalf("report only = %d %+v", rec.Code, got)
	}

	require := true
	closed, err := (*f.e.Store()).CreateApp(ctx, state.App{AccountID: (*f.e.Acct()).ID, Slug: "visual-closed", RequireAuthn: require})
	if err != nil {
		t.Fatal(err)
	}
	rec := f.e.Do(t, http.MethodPut, "/v1/apps/"+closed.Slug+"/visual-check", api.SetVisualCheckRequest{Paths: []string{"/"}}, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeConflict)
	if !strings.Contains(rec.Body.String(), "--no-require-authn") {
		t.Errorf("the refusal does not say what to do: %s", rec.Body)
	}

	free := apidserver.Setup(t, api.PlanFree)
	if _, err := (*free.Store()).CreateApp(ctx, state.App{AccountID: (*free.Acct()).ID, Slug: "visual-free"}); err != nil {
		t.Fatal(err)
	}
	apidserver.AssertProblem(t, free.Do(t, http.MethodPut, "/v1/apps/visual-free/visual-check", api.SetVisualCheckRequest{Paths: []string{"/"}}, nil),
		http.StatusPaymentRequired, api.CodePlanVisualChecksNotAllowed)
}

// Releases deployed without traffic, or with a share of it, wait as a canary
// does. Their rollout is complete from the moment they are live.
func TestVisualCheckHoldsAReleaseStagedByHand(t *testing.T) {
	ctx := context.Background()
	for name, percent := range map[string]int{"no traffic": 0, "a split": 10} {
		t.Run(name, func(t *testing.T) {
			f := newVisualFixture(ctx, t, "visual-staged")
			store := *f.e.Store()
			if err := store.MarkDeploymentSuperseded(ctx, f.canary.ID); err != nil {
				t.Fatal(err)
			}
			d, err := store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, ImageDigest: "sha256:staged", TrafficPercent: percent, TrafficPercentExplicit: true,
				CreatedAt: time.Now().UTC().Add(2 * time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			held := func() string {
				t.Helper()
				got, err := store.DeploymentByID(ctx, d.ID)
				if err != nil {
					t.Fatal(err)
				}
				if p := (*f.e.S()).ApprovalTrafficProblemForTest(ctx, f.app, got); p != nil {
					return p.Code
				}
				return ""
			}
			if got := held(); got != api.CodeVisualCheckRequired {
				t.Fatalf("staged release: %q, want it held", got)
			}
			apidserver.AssertProblem(t, f.e.Do(t, http.MethodPatch, "/v1/deployments/"+d.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 100}, nil),
				http.StatusConflict, api.CodeVisualCheckRequired)
			f.canary = d
			f.finish(ctx, t, api.VisualCheckChanged)
			if rec := f.e.Do(t, http.MethodPost, "/v1/deployments/"+d.ID+"/visual-check/accept", nil, nil); rec.Code != http.StatusOK {
				t.Fatalf("accept = %d %s", rec.Code, rec.Body)
			}
			if got := held(); got != "" {
				t.Fatalf("accepted release: %q", got)
			}
		})
	}
}

// A release that served is one to go back to, and going back never waits.
func TestVisualCheckDoesNotHoldGoingBack(t *testing.T) {
	ctx := context.Background()
	f := newVisualFixture(ctx, t, "visual-back")
	d := f.canary
	d.CanaryTotalSteps, d.CanaryPreset, d.RolloutState, d.TrafficPercentExplicit = 0, "none", "complete", true
	done := time.Now()
	d.RolloutCompletedAt, d.PromotedAt = &done, &done
	for _, percent := range []int{0, 50} {
		d.TrafficPercent = percent
		if p := (*f.e.S()).ApprovalTrafficProblemForTest(ctx, f.app, d); p != nil {
			t.Fatalf("at %d%%: %+v", percent, p)
		}
	}
}

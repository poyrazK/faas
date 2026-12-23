package state_test

// adr: 20261219113705 — amendment 3, pending members of managed projects.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemProjectPendingMembers(t *testing.T) { projectPendingMembers(t, state.NewMemStore()) }

// projectPendingMembers adds apps to a project with an active production
// release: refused without the managed flag, pending with it, skipped by
// production publication until a release includes them.
func projectPendingMembers(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	managed := state.WithManagedProjectAdditions(ctx)
	adder := store.(state.ProjectAppAdder)
	releases := store.(state.ProjectReleaseSetStore)
	pending := store.(state.ProjectPendingMemberReader)
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "pending-members@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	acct, org := owner.Account, owner.PersonalOrg
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: "pending-shop"})
	if err != nil {
		t.Fatal(err)
	}
	pinned := state.AppManifest{RevisionPinTTLSeconds: 60}
	liveProduction := func(app state.App) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("b", 64)})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	apiApp, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "pending-api", WorkloadName: "pending-api", RAMMB: 256, Manifest: pinned})
	if err != nil {
		t.Fatal(err)
	}
	apiDeploy := liveProduction(apiApp)
	publish := func(members ...state.ProjectReleaseMember) error {
		_, err := releases.PublishProjectReleaseSet(ctx, acct.ID, project.ID, "production", 60, members)
		return err
	}
	apiMember := state.ProjectReleaseMember{AppID: apiApp.ID, DeploymentID: apiDeploy.ID}
	if err := publish(apiMember); err != nil {
		t.Fatalf("first production release: %v", err)
	}
	wantPending := func(ids ...string) {
		t.Helper()
		got, err := pending.ProjectPendingMembers(ctx, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(ids)
		if !slices.Equal(got, ids) {
			t.Fatalf("pending members = %v, want %v", got, ids)
		}
	}

	web, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: "pending-web", RAMMB: 256, Manifest: pinned})
	if err != nil {
		t.Fatal(err)
	}
	webDeploy := liveProduction(web)
	addWeb := state.ProjectAppAddition{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, AppID: web.ID}
	if _, err := adder.AddAppToProject(ctx, addWeb); !errors.Is(err, state.ErrProjectAppManaged) {
		t.Fatalf("add to a released project without the flag = %v, want ErrProjectAppManaged", err)
	}
	if _, err := adder.AddAppsToProject(managed, []state.ProjectAppAddition{addWeb}, true); err != nil {
		t.Fatalf("dry run with the flag: %v", err)
	}
	wantPending()
	if moved, err := adder.AddAppToProject(managed, addWeb); err != nil || moved.ProjectID != project.ID {
		t.Fatalf("add with the flag = project %q %v", moved.ProjectID, err)
	}
	wantPending(web.ID)

	created := state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: project.ID, AddToProject: true, Slug: "pending-auth", WorkloadName: "pending-auth", RAMMB: 256}
	if _, err := store.CreateAppIfUnderQuota(ctx, created, api.MustLimitsFor(api.PlanPro)); !errors.Is(err, state.ErrProjectAppManaged) {
		t.Fatalf("create in a released project without the flag = %v, want ErrProjectAppManaged", err)
	}
	auth, err := store.CreateAppIfUnderQuota(managed, created, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatalf("create with the flag: %v", err)
	}
	wantPending(web.ID, auth.ID)
	// wantServing checks every reader of the active release: a member resolves
	// to its release, an app outside it to no release, so the gateway and the
	// scheduler use its own weighted deployment.
	wantServing := func(app state.App, member string) {
		t.Helper()
		release, got, err := releases.ResolveProjectRelease(ctx, app.ID, "production", "")
		if err != nil || got != member || (release == "") != (member == "") {
			t.Fatalf("%s resolves to release %q deployment %q %v, want deployment %q", app.Slug, release, got, err, member)
		}
		serving, candidate, err := store.(interface {
			ReadProductionGraphDeployments(context.Context, state.App) (string, string, error)
		}).ReadProductionGraphDeployments(ctx, state.App{ID: app.ID, AccountID: acct.ID, ProjectID: project.ID})
		if err != nil || serving != member || candidate != "" {
			t.Fatalf("%s production graph = %q %q %v, want %q", app.Slug, serving, candidate, err, member)
		}
		outside, err := store.(state.ProjectReleaseOutsideReader).AppOutsideProductionRelease(ctx, app.ID)
		if err != nil || outside != (member == "") {
			t.Fatalf("%s outside the release = %v %v", app.Slug, outside, err)
		}
		// The gateway reads the same answers in its own snapshots.
		if err := store.(interface {
			WithInvocationVersionSnapshot(context.Context, func(state.InvocationVersionReader) error) error
		}).WithInvocationVersionSnapshot(ctx, func(reader state.InvocationVersionReader) error {
			_, got, err := reader.(interface {
				ResolveProjectRelease(context.Context, string, string, string) (string, string, error)
			}).ResolveProjectRelease(ctx, app.ID, "production", "")
			if err == nil && got != member {
				t.Errorf("%s snapshot resolves to %q, want %q", app.Slug, got, member)
			}
			return err
		}); err != nil {
			t.Fatalf("%s routing snapshot: %v", app.Slug, err)
		}
		if hosts, ok := store.(state.PublicHostPolicySnapshotStore); ok {
			if err := hosts.WithPublicHostPolicySnapshot(ctx, func(reader state.PublicHostPolicyReader) error {
				outside, err := reader.(state.ProjectReleaseOutsideReader).AppOutsideProductionRelease(ctx, app.ID)
				if err == nil && outside != (member == "") {
					t.Errorf("%s host snapshot outside = %v", app.Slug, outside)
				}
				return err
			}); err != nil {
				t.Fatalf("%s host snapshot: %v", app.Slug, err)
			}
		}
	}
	wantServing(apiApp, apiDeploy.ID)
	wantServing(web, "")
	// Calls between a member and a pending app are routed by weights too.
	for _, call := range [][3]string{{web.ID, webDeploy.ID, apiApp.ID}, {apiApp.ID, apiDeploy.ID, web.ID}, {web.ID, "", apiApp.ID}} {
		if release, target, err := releases.ResolveServiceRelease(ctx, call[0], call[1], call[2], ""); err != nil || release != "" || target != "" {
			t.Fatalf("service call %v = %q %q %v, want no release", call, release, target, err)
		}
	}

	// Releases that leave the pending apps out still publish.
	if err := publish(apiMember); err != nil {
		t.Fatalf("release without the pending apps: %v", err)
	}
	wantPending(web.ID, auth.ID)
	// One that includes an app makes it a full member.
	webMember := state.ProjectReleaseMember{AppID: web.ID, DeploymentID: webDeploy.ID}
	if err := publish(apiMember, webMember); err != nil {
		t.Fatalf("release with web: %v", err)
	}
	wantPending(auth.ID)
	wantServing(web, webDeploy.ID)
	// A new release that leaves the joined web out is incomplete.
	newerAPI := state.ProjectReleaseMember{AppID: apiApp.ID, DeploymentID: liveProduction(apiApp).ID}
	if err := publish(newerAPI); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("new release leaving out the joined web = %v, want ErrConflict", err)
	}
	// Restoring a release from before web joined is a rollback and publishes.
	if err := publish(apiMember); err != nil {
		t.Fatalf("roll back to the release before web joined: %v", err)
	}
	// The rollback leaves web pending again, serving its own deployment, and
	// later releases may leave it out.
	wantPending(web.ID, auth.ID)
	wantServing(web, "")
	if err := publish(newerAPI); err != nil {
		t.Fatalf("release without web after the rollback: %v", err)
	}
	if err := publish(newerAPI, webMember); err != nil {
		t.Fatalf("roll forward with web: %v", err)
	}

	// A repository-linked project manages its apps before its first release.
	// That release's fallback check covers a pending app only when the
	// caller names it, on both stores.
	linked, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: "pending-linked", RepoFullName: "acme/pending-linked"})
	if err != nil {
		t.Fatal(err)
	}
	core, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, ProjectID: linked.ID, Slug: "pending-core", WorkloadName: "pending-core", RAMMB: 256, Manifest: pinned})
	if err != nil {
		t.Fatal(err)
	}
	coreMember := state.ProjectReleaseMember{AppID: core.ID, DeploymentID: liveProduction(core).ID}
	worker, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: "pending-worker", RAMMB: 256, Manifest: pinned})
	if err != nil {
		t.Fatal(err)
	}
	workerMember := state.ProjectReleaseMember{AppID: worker.ID, DeploymentID: liveProduction(worker).ID}
	if _, err := adder.AddAppToProject(managed, state.ProjectAppAddition{AccountID: acct.ID, OrgID: org.ID, ProjectID: linked.ID, AppID: worker.ID}); err != nil {
		t.Fatalf("add to a repository-linked project: %v", err)
	}
	guarded := store.(state.ProjectReleaseSetPromotionStore)
	if _, err := guarded.PublishProjectReleaseSetIfActive(ctx, acct.ID, linked.ID, "production", "", []state.ProjectReleaseMember{coreMember}, 60,
		[]state.ProjectReleaseMember{coreMember, workerMember}); err != nil {
		t.Fatalf("first release including the pending worker, fallback without it: %v", err)
	}
	got, err := pending.ProjectPendingMembers(ctx, linked.ID)
	if err != nil || len(got) != 0 {
		t.Fatalf("pending members after the first release = %v %v, want none", got, err)
	}
}

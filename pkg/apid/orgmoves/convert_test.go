package orgmoves_test

// adr: 20261204061753

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestConvert pins the answers of converting an organization to a personal
// account: what moves, and the refusals that name what to fix.
func TestConvert(t *testing.T) {
	setup := func(t *testing.T, prefix string) (*state.MemStore, state.Account, state.Account, state.Org) {
		t.Helper()
		ctx := t.Context()
		store := state.NewMemStore()
		alice, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: prefix + "-alice@example.com", Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		bob, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: prefix + "-bob@example.com", Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		org, err := store.CreateOrg(ctx, state.Org{Slug: prefix + "-co", Name: "Co", Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, org.ID, alice.Account.ID, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
		project, err := store.CreateProject(ctx, state.Project{AccountID: alice.Account.ID, OrgID: org.ID, Slug: "shop"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateApp(ctx, state.App{AccountID: alice.Account.ID, OrgID: org.ID, ProjectID: project.ID, Slug: prefix + "-api", WorkloadName: "api", RAMMB: 256, Status: state.AppActive}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateApp(ctx, state.App{AccountID: alice.Account.ID, OrgID: org.ID, Slug: prefix + "-solo", RAMMB: 256, Status: state.AppActive}); err != nil {
			t.Fatal(err)
		}
		return store, alice.Account, bob.Account, org
	}

	t.Run("a dry run lists each project and app with the personal account", func(t *testing.T) {
		store, alice, _, org := setup(t, "odry")
		out, problem := orgmoves.Convert(t.Context(), store, alice, org, true)
		if problem != nil {
			t.Fatal(problem)
		}
		r := out.Response
		if !r.DryRun || r.Org != org.Slug || r.PersonalOrg == "" || len(r.Moves) != 2 {
			t.Fatalf("dry run = %+v", r)
		}
		if r.Moves[0].Kind != "project" || r.Moves[0].Name != "shop" || r.Moves[0].ToOrg != r.PersonalOrg ||
			len(r.Moves[0].Apps) != 1 || r.Moves[0].Apps[0] != "odry-api" {
			t.Fatalf("project move = %+v", r.Moves[0])
		}
		if r.Moves[1].Kind != "app" || r.Moves[1].Name != "odry-solo" {
			t.Fatalf("app move = %+v", r.Moves[1])
		}
	})

	for _, tc := range []struct {
		name    string
		arrange func(t *testing.T, store *state.MemStore, bob state.Account, org state.Org)
		status  int
		want    string
	}{
		{"another member", func(t *testing.T, store *state.MemStore, bob state.Account, org state.Org) {
			if err := store.AddOrgMember(t.Context(), org.ID, bob.ID, state.OrgRoleViewer, nil); err != nil {
				t.Fatal(err)
			}
		}, http.StatusConflict, "has members besides you"},
		{"another account's app", func(t *testing.T, store *state.MemStore, bob state.Account, org state.Org) {
			if _, err := store.CreateApp(t.Context(), state.App{AccountID: bob.ID, OrgID: org.ID, Slug: "obobs-app", RAMMB: 256}); err != nil {
				t.Fatal(err)
			}
		}, http.StatusConflict, "created by another account (a personal account holds only its own): app obobs-app"},
	} {
		t.Run(tc.name+" refuses", func(t *testing.T) {
			store, alice, bob, org := setup(t, "o"+strings.ReplaceAll(tc.name, " ", "")[:6])
			tc.arrange(t, store, bob, org)
			_, problem := orgmoves.Convert(t.Context(), store, alice, org, false)
			if problem == nil || problem.Status != tc.status || !strings.Contains(problem.Detail, tc.want) {
				t.Fatalf("convert = %+v, want %d containing %q", problem, tc.status, tc.want)
			}
		})
	}

	t.Run("a personal plan that does not fit names the app and moves nothing", func(t *testing.T) {
		store, alice, _, org := setup(t, "ofit")
		alice.Plan = api.PlanFree // one deployed app
		_, problem := orgmoves.Convert(t.Context(), store, alice, org, false)
		if problem == nil || !strings.HasPrefix(problem.Detail, "Nothing was converted.") {
			t.Fatalf("convert over the personal plan = %+v", problem)
		}
		app, err := store.AppBySlug(t.Context(), "ofit-api")
		if err != nil || app.OrgID != org.ID {
			t.Fatalf("app after a refused conversion = %+v, %v", app, err)
		}
	})
}

// TestConvertProblemWrappedSentinels pins that a move's source-unavailable
// and changed refusals answer for the whole conversion, though the store
// wraps them in the move that hit them.
func TestConvertProblemWrappedSentinels(t *testing.T) {
	org := state.Org{Slug: "acme"}
	for _, tc := range []struct {
		err   error
		title string
	}{
		{state.ErrOrgResourceMoveSourceUnavailable, "Organization cannot give up apps"},
		{state.ErrOrgResourceMoveChanged, "Changed during the conversion"},
	} {
		wrapped := &state.OrgConvertMoveError{Kind: state.OrgResourceMoveApp, Name: "api", Err: tc.err}
		if got := orgmoves.ConvertProblem(wrapped, org, api.PlanPro); got.Status != http.StatusConflict || got.Title != tc.title {
			t.Errorf("ConvertProblem(%v) = %d %q, want 409 %q", tc.err, got.Status, got.Title, tc.title)
		}
	}
}

// TestConversionMails pins that a conversion sends one summary to the actor,
// naming what moved and the actor's own revoked keys, and one mail to each
// other creator of a revoked key.
func TestConversionMails(t *testing.T) {
	c := orgmoves.Conversion{
		Response: api.OrgConvertResponse{PersonalOrg: "alice", Moves: []api.OrgMoveResponse{{Kind: "project", Name: "shop"}, {Kind: "app", Name: "solo"}}},
		RevokedKeys: []state.OrgConvertedKey{
			{ID: "k1", AccountID: "alice-id", Label: "ci"},
			{ID: "k2", AccountID: "bob-id"},
		},
	}
	if !c.Changed() || (orgmoves.Conversion{}).Changed() {
		t.Fatal("Changed must be true only when something moved or was revoked")
	}
	mails := c.Mails("alice-id", "Alice")
	if len(mails) != 2 || mails[0].AccountID != "alice-id" || mails[1].AccountID != "bob-id" {
		t.Fatalf("mails = %+v", mails)
	}
	for _, want := range []string{"moved: project shop, app solo", "revoked API keys: ci"} {
		if !strings.Contains(mails[0].Change, want) {
			t.Errorf("summary %q lacks %q", mails[0].Change, want)
		}
	}
	if !strings.Contains(mails[1].Change, "(unnamed key)") {
		t.Errorf("creator mail %q does not name the unnamed key", mails[1].Change)
	}
}

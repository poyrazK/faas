package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261021101117: intervening sealed variable changes use the project
// secret listing's access rules and carry only mutation metadata.
func TestProjectReleaseTimelineShowsSealedVariableRotations(t *testing.T) {
	ctx := t.Context()
	e := apidserver.Setup(t, api.PlanPro)
	store, creator := *e.Store(), *e.Acct()
	org, err := store.CreateOrg(ctx, state.Org{Slug: "rotation-company", Name: "Rotation Co", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, creator.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountProviderCustomerID(ctx, org.ID, "cus_rotation_company"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccountStripeSubscriptionItem(ctx, org.ID, "si_rotation_company"); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: org.ID, OrgID: org.ID, Slug: "checkout"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: org.ID, OrgID: org.ID, ProjectID: project.ID, Slug: "checkout-api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", ImageDigest: "sha256:sealed-history"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	activate := func() {
		t.Helper()
		if _, err := store.PublishProjectReleaseSet(ctx, org.ID, project.ID, "production", 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: dep.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	write := func(key, hash string) {
		t.Helper()
		if _, err := store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{
			AccountID: org.ID, ProjectID: project.ID, EnvironmentSlug: "production", Key: key,
			Ciphertext: []byte("private-fixture-envelope"), Kid: "age1privatefixture", ValueHash: hash,
		}, 100); err != nil {
			t.Fatal(err)
		}
	}

	write("CHECKOUT_CREDENTIAL", "private-hash-0")
	activate()
	for i := range api.ProjectActivationInterveningPageSize - 1 {
		write(fmt.Sprintf("TEMP_%02d", i), "private-hash-tmp")
	}
	write("CHECKOUT_CREDENTIAL", "private-hash-1")
	write("CHECKOUT_CREDENTIAL", "private-hash-1") // Equal-value writes are not rotations.
	write("CHECKOUT_CREDENTIAL", "private-hash-2")
	if err := store.DeleteProjectEnvironmentSecret(ctx, org.ID, project.ID, "production", "TEMP_00"); err != nil {
		t.Fatal(err)
	}
	activate()
	write("CHECKOUT_CREDENTIAL", "private-hash-3") // Outside the interval.

	_, viewer := sharedAppMember(t, store, org, state.OrgRoleViewer, api.ScopesAdminOnly)
	_, billing := sharedAppMember(t, store, org, state.OrgRoleBilling, api.ScopesAdminOnly)
	path := "/v1/orgs/" + org.Slug + "/projects/" + project.Slug + "/environments/production/release-sets/activations"
	list := e.Do(t, http.MethodGet, path, nil, viewer)
	var history api.ProjectReleaseActivationPage
	if err := json.Unmarshal(list.Body.Bytes(), &history); err != nil || list.Code != http.StatusOK || len(history.Items) != 2 {
		t.Fatalf("activation history = %d %s (%v)", list.Code, list.Body, err)
	}
	pair := path + "/" + history.Items[0].ID + "?against_activation=" + history.Items[1].ID
	read := func(query string) api.ProjectReleaseActivationDiff {
		t.Helper()
		rec := e.Do(t, http.MethodGet, pair+query, nil, viewer)
		if rec.Code != http.StatusOK {
			t.Fatalf("activation review = %d %s", rec.Code, rec.Body)
		}
		for _, private := range []string{"private-hash", "age1privatefixture", "ciphertext", "value_hash", "private-fixture-envelope"} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatal("activation review exposed sealed variable material")
			}
		}
		var out api.ProjectReleaseActivationDiff
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if plain := read(""); plain.ImpactTimeline != nil {
		t.Fatal("sealed history appeared on a plain activation diff")
	}
	review := read("&impact_timeline=true")
	if len(review.Workloads) != 0 || review.ImpactTimeline == nil {
		t.Fatalf("expected unchanged workloads and an impact timeline: %+v", review)
	}
	page := review.ImpactTimeline.SealedVariableChanges
	if page == nil || page.Coverage != api.ProjectReleaseImpactComplete || page.RecordingStartedAt == nil ||
		page.NextBefore == "" || len(page.Items) != api.ProjectActivationInterveningPageSize {
		t.Fatalf("sealed variable changes = %+v", page)
	}
	rotations, removals := 0, 0
	seen := make(map[string]bool, len(page.Items))
	for i, change := range page.Items {
		if seen[change.ID] || i > 0 && page.Items[i-1].RecordedAt.Before(change.RecordedAt) {
			t.Fatalf("repeated or out-of-order sealed change: %+v", change)
		}
		seen[change.ID] = true
		switch change.Operation {
		case "rotated":
			if change.Key != "CHECKOUT_CREDENTIAL" {
				t.Fatalf("unexpected rotation: %+v", change)
			}
			rotations++
		case "removed":
			if change.Key != "TEMP_00" {
				t.Fatalf("unexpected removal: %+v", change)
			}
			removals++
		case "added":
			if !strings.HasPrefix(change.Key, "TEMP_") {
				t.Fatalf("unexpected addition: %+v", change)
			}
		default:
			t.Fatalf("unexpected sealed change: %+v", change)
		}
	}
	if rotations != 2 || removals != 1 {
		t.Fatalf("got %d rotations and %d removals, want two rotations and one removal", rotations, removals)
	}
	query := "&impact_timeline=true&sealed_before=" + url.QueryEscape(page.NextBefore)
	older := read(query).ImpactTimeline
	if older == nil || len(older.Items) != 0 || older.ConfigPublications != nil || older.FlagPublications != nil ||
		older.GatewayEdits != nil || older.SealedVariableChanges == nil || len(older.SealedVariableChanges.Items) != 2 ||
		older.SealedVariableChanges.NextBefore != "" {
		t.Fatalf("sealed-only continuation = %+v", older)
	}
	for _, change := range older.SealedVariableChanges.Items {
		if seen[change.ID] || change.Operation != "added" || !strings.HasPrefix(change.Key, "TEMP_") {
			t.Fatalf("unexpected continuation change: %+v", change)
		}
		seen[change.ID] = true
	}
	if rec := e.Do(t, http.MethodGet, pair+query, nil, billing); rec.Code != http.StatusForbidden ||
		strings.Contains(rec.Body.String(), "CHECKOUT_CREDENTIAL") {
		t.Fatalf("billing role read sealed history: %d %s", rec.Code, rec.Body)
	}
	for _, invalid := range []string{"&sealed_before=" + url.QueryEscape(page.NextBefore), "&impact_timeline=true&sealed_before=malformed", query + "&config_before=1"} {
		if rec := e.Do(t, http.MethodGet, pair+invalid, nil, viewer); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid sealed continuation = %d %s", rec.Code, rec.Body)
		}
	}
}

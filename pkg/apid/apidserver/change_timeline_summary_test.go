package apidserver_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r84: renames, env changes and webhooks of a personal account's
// app were missing from the timeline; their audit rows now label them.
func TestAuditChangeLabel(t *testing.T) {
	for _, tc := range []struct {
		kind, data, want string
	}{
		{"app.renamed", `{"from":"old-api","to":"new-api"}`, "old-api → new-api"},
		{"env.set", `{"name":"TOKEN"}`, "TOKEN"},
		{"env.set", `{"names":["A","B"]}`, "A, B"},
		{"app.webhook_created", `{"webhook_id":"0b9f6a52-1d1f-4a7b-9b1e-2f1d3c4b5a69"}`, "0b9f6a52"},
		{"domain.added", `{"domain":"shop.example.com"}`, "shop.example.com"},
		{"app.parked", `{"status":"parked"}`, ""},
	} {
		if got := apidserver.AuditChangeLabel(tc.kind, []byte(tc.data)); got != tc.want {
			t.Errorf("AuditChangeLabel(%s, %s) = %q, want %q", tc.kind, tc.data, got, tc.want)
		}
	}
}

// Prod hunt r84: every park flapped health healthy<->unknown into the
// timeline; only real health changes stay.
func TestHealthConfidenceFlap(t *testing.T) {
	for _, tc := range []struct {
		previous, current string
		flap              bool
	}{
		{"healthy", "unknown", true},
		{"unknown", "healthy", true},
		{"healthy", "degraded", false},
		{"unknown", "unhealthy", false},
		{"", "unknown", true},
		{"unknown", "unknown", true},
		{"unhealthy", "unhealthy", true},
		{"", "healthy", false},
		{"unhealthy", "unknown", false},
	} {
		if got := apidserver.HealthConfidenceFlap(tc.previous, tc.current); got != tc.flap {
			t.Errorf("HealthConfidenceFlap(%q, %q) = %v, want %v", tc.previous, tc.current, got, tc.flap)
		}
	}
}

// Prod hunts r88/r94: the change timeline printed raw kinds and recorded a
// failed rollback as "Rollback recorded" on both deployments.
func TestDeploymentChangeSummaryNamesOutcome(t *testing.T) {
	const dep = "0b9f6a52-1d1f-4a7b-9b1e-2f1d3c4b5a69"
	for _, tc := range []struct {
		row  state.AppChangeRow
		want string
	}{
		{state.AppChangeRow{Kind: "deploy.rolled_back", Phase: "failed", ErrorCode: "target_not_ready", DeploymentID: dep}, "failed; the serving release kept its traffic (target_not_ready)"},
		{state.AppChangeRow{Kind: "deploy.rolled_back", Phase: "preparing", DeploymentID: dep}, "Rollback to deployment"},
		{state.AppChangeRow{Kind: "deploy.rolled_back", Phase: "complete", DeploymentID: dep}, "completed"},
		{state.AppChangeRow{Kind: "deploy.rolled_back", DeploymentID: dep}, "Rollback recorded for deployment"},
		{state.AppChangeRow{Kind: "deploy.rollout_held", DeploymentID: dep}, "held by its health gate"},
		{state.AppChangeRow{Kind: "deploy.some_new_kind", DeploymentID: dep}, "Some new kind for deployment"},
	} {
		got := apidserver.DeploymentChangeSummary(tc.row)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "deploy.") {
			t.Errorf("%s/%s: summary %q, want it to contain %q and no raw kind", tc.row.Kind, tc.row.Phase, got, tc.want)
		}
	}
}

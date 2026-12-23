package apidserver

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCanRestageFirstGitProduction(t *testing.T) {
	app := state.App{ID: uuid.NewString(), Slug: "first-prod"}
	dep := state.Deployment{
		ID: uuid.NewString(), AppID: app.ID, CommitSHA: strings.Repeat("a", 40),
		Scope: api.DefaultEnvScope, Kind: state.DeploymentKindGitHub, TrafficPercentExplicit: true,
	}
	previewID := uuid.NewString()
	verification := &api.PreviewVerificationResponse{
		DeploymentID: dep.ID, RootSlug: app.Slug, CommitSHA: dep.CommitSHA, HTTPStatus: 503, CheckedAt: time.Now().UTC(),
	}
	activation := func(status string) *state.FirstGitActivation {
		return &state.FirstGitActivation{Status: status,
			FirstGitActivationTarget: state.FirstGitActivationTarget{DeploymentID: dep.ID}}
	}
	for _, row := range []struct {
		name         string
		status       state.DeploymentStatus
		previewID    string
		activation   *state.FirstGitActivation
		verification *api.PreviewVerificationResponse
		traffic      int
		want         bool
	}{
		{name: "failed first build", status: state.DeployFailed, previewID: previewID, want: true},
		{name: "cancelled first build", status: state.DeployCancelled, previewID: previewID, want: true},
		{name: "failed stage response", status: state.DeployLive, previewID: previewID, verification: verification, want: true},
		{name: "withdrawn activation", status: state.DeployLive, previewID: previewID, activation: activation(api.FirstGitActivationWithdrawn), want: true},
		{name: "active stage", status: state.DeployLive, previewID: previewID},
		{name: "pending activation", status: state.DeployLive, previewID: previewID, activation: activation(api.FirstGitActivationPending)},
		{name: "previously verified", status: state.DeployLive, previewID: previewID, activation: activation(api.FirstGitActivationVerified)},
		{name: "still serving", status: state.DeployLive, previewID: previewID, activation: activation(api.FirstGitActivationWithdrawn), traffic: 100},
		{name: "ordinary failed deploy", status: state.DeployFailed},
	} {
		t.Run(row.name, func(t *testing.T) {
			candidate := dep
			candidate.Status = row.status
			candidate.TrafficPercent = row.traffic
			candidate.StageState, _ = json.Marshal(state.StageState{
				FirstGitProductionPreviewID: row.previewID, FirstGitProductionActivation: row.activation,
				FirstGitProductionProof: row.verification,
			})
			if got := state.CanRestageFirstGitProduction(app, candidate); got != row.want {
				t.Fatalf("can restage = %v, want %v", got, row.want)
			}
		})
	}
}

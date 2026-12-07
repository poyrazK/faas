package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// The deployment journal contains the declaration and the name of the local
// owner-URL variable. The value of that variable stays out of the journal.
type deployPostgresChangesStep struct {
	Desired  *api.PutPostgresChangesRequest `json:"desired"`
	OwnerEnv string                         `json:"owner_env,omitempty"`
	Done     bool                           `json:"done,omitempty"`
}

func readDeployPostgresChanges(dir string) (*deployPostgresChangesStep, error) {
	if dir == "" {
		return nil, nil
	}
	manifest, _, err := gregalemanifest.Load(dir)
	if err != nil {
		return nil, err
	}
	if manifest == nil || manifest.PostgresChanges == nil {
		// Source intake stages retirement with the release. The CLI only
		// journals an explicit declaration, including local BYO installation.
		return nil, nil
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	desired, err := manifest.PostgresChanges.Request()
	if err != nil {
		return nil, err
	}
	return &deployPostgresChangesStep{Desired: &desired, OwnerEnv: manifest.PostgresChanges.ConnectionURLEnv}, nil
}

func (s *savedDeploySession) applyActivatedPostgresChanges(ctx context.Context, client postgresChangesClient, deployment api.DeploymentResponse) error {
	step := s.record.PostgresChanges
	if !step.pending() || deployment.Status != statusLive ||
		!deploymentRolloutComplete(deployment) || deployment.TrafficPercent != 100 {
		return nil
	}
	if deployment.ID != s.record.DeploymentID || deployment.AppID != s.record.AppID {
		return deployRecoveryConflict("saved Postgres Changes deployment identity changed")
	}
	complete, err := step.apply(ctx, client, s.record.AppSlug, deployment.ID)
	if err != nil {
		return err
	}
	if !complete {
		PrintWarn(os.Stderr, "Postgres Changes installation pending. Set %s and resume this deployment or run gregale postgres-changes install --app %s.", step.OwnerEnv, s.record.AppSlug)
		return nil
	}
	step.Done = true
	if err := s.save(); err != nil {
		step.Done = false
		return fmt.Errorf("save completed Postgres Changes: %w", err)
	}
	return nil
}

// Empty steps from older journals can be left to server-side retirement.
func (step *deployPostgresChangesStep) pending() bool {
	return step != nil && step.Desired != nil && !step.Done
}

func (step deployPostgresChangesStep) apply(ctx context.Context, client postgresChangesClient, slug, deployment string) (bool, error) {
	status, err := client.PutPostgresChanges(ctx, slug, *step.Desired, deployment)
	var response *api.APIError
	if errors.As(err, &response) && (response.Problem.Code == "postgres_changes_unavailable" ||
		response.Problem.Code == api.CodePlanFeatureGated) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("reconcile Postgres Changes for the live deployment: %w", err)
	}
	if status.Managed || (status.PendingInstall == nil && status.Connected && status.CaptureID != "") {
		return true, nil
	}
	if status.PendingInstall == nil {
		return false, errors.New("no pending installation was returned for the Postgres Changes declaration")
	}
	if pending := status.PendingInstall.DeploymentID; pending != "" && pending != deployment {
		pendingID, pendingErr := uuid.Parse(pending)
		deploymentID, deploymentErr := uuid.Parse(deployment)
		if pendingErr != nil || deploymentErr != nil || pendingID != deploymentID {
			return false, errors.New("the Postgres Changes installation belongs to another deployment")
		}
	}
	if os.Getenv(step.OwnerEnv) == "" {
		return false, nil
	}
	err = installPostgresChanges(ctx, client, slug, step.OwnerEnv, postgresChangesInstallTarget{
		deploymentID: status.PendingInstall.DeploymentID, captureID: status.PendingInstall.CaptureID,
	})
	return err == nil, err
}

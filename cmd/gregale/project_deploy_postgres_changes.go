package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type projectPostgresChanges struct {
	Slug           string `json:"slug"`
	OwnerEnv       string `json:"owner_env"`
	InstallCommand string `json:"install_command"`
}

func (s *savedDeploySession) pendingProjectPostgresChanges(apply api.ApplyResponse) []projectPostgresChanges {
	builds := make(map[string]api.AppliedBuild, len(apply.Builds))
	for _, build := range apply.Builds {
		builds[build.DeploymentID] = build
	}
	var result []projectPostgresChanges
	for _, row := range s.record.Project.Workloads {
		if row.PostgresChanges == nil || row.CaptureDone {
			continue
		}
		build := builds[row.DeploymentID]
		if build.Error != "" || build.DeploymentStatus != "" && build.DeploymentStatus != statusLive {
			continue
		}
		env := row.PostgresChanges.OwnerEnv
		result = append(result, projectPostgresChanges{Slug: row.Slug, OwnerEnv: env,
			InstallCommand: deployRecoveryCLI() + " postgres-changes install --app " + row.Slug + " --connection-url-env " + env})
	}
	return result
}

func (s *savedDeploySession) finishProjectPostgresChanges(ctx context.Context, client postgresChangesClient, apply api.ApplyResponse) error {
	live := make(map[string]api.AppliedBuild, len(apply.Builds))
	for _, build := range apply.Builds {
		if build.DeploymentStatus == statusLive && build.Error == "" {
			live[build.DeploymentID] = build
		}
	}
	var failures []error
	for i := range s.record.Project.Workloads {
		row := &s.record.Project.Workloads[i]
		build, ok := live[row.DeploymentID]
		if !ok || row.PostgresChanges == nil || row.CaptureDone || build.Slug != row.Slug || build.AppID != row.AppID {
			continue
		}
		install := row.PostgresChanges
		step := deployPostgresChangesStep{Desired: &install.Request, OwnerEnv: install.OwnerEnv}
		done, err := step.apply(ctx, client, row.Slug, row.DeploymentID)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", row.Slug, err))
		} else if done {
			row.CaptureDone = true
			if err := s.save(); err != nil {
				row.CaptureDone = false
				failures = append(failures, fmt.Errorf("save Postgres Changes for %s: %w", row.Slug, err))
			}
		}
	}
	return errors.Join(failures...)
}

func finishProjectDeploy(ctx context.Context, client postgresChangesClient, plan api.PlanResponse, apply api.ApplyResponse, session *savedDeploySession, timeouts []projectWaitTimeout, deadline time.Duration) int {
	err := session.finishProjectPostgresChanges(ctx, client, apply)
	code := renderProjectDeployReceiptAfterWait(plan, apply, session, timeouts, deadline)
	if err != nil {
		return printErr("Project Postgres Changes setup remains pending; resume with "+session.resumeCommand(), err)
	}
	return code
}

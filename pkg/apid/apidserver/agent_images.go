package apidserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tarball"
)

// agentImageBuilds wires the build apps of agent images (ADR-20261223120000
// §6). They are sandbox template build apps with a pool of their own.
func (s *server) agentImageBuilds() agents.ImageBuilds {
	return agents.ImageBuilds{CreateApp: s.createAgentImageApp, Build: s.buildAgentImage, DeleteApp: s.deleteAgentImageApp,
		Narrow: func(archive, dir, path string) error {
			found, err := narrowTarGz(archive, dir, agentimage.Dockerfile, nil, path)
			if err == nil && !found {
				err = agentimage.ErrNoDockerfile
			}
			return err
		}}
}

func (s *server) createAgentImageApp(ctx context.Context, acct state.Account) (string, *api.Problem) {
	limits := api.MustLimitsFor(acct.Plan)
	for attempt := 0; ; attempt++ {
		app, prob := s.templateBuildApp(acct, limits)
		if prob != nil {
			return "", prob
		}
		app.ManagedKind = state.AppManagedKindAgentImage
		created, err := s.store.CreateAppIfUnderQuota(ctx, app, limits)
		var quota *state.QuotaError
		switch {
		case err == nil:
			s.emitAppCreated(ctx, created)
			return created.ID, nil
		case errors.As(err, &quota) && quota.Kind == state.QuotaErrorKindAgentImages:
			return "", api.ErrAgentLimit(acct.Plan, "AgentImagesPerAccount", quota.Limit, quota.Observed+1)
		case errors.As(err, &quota):
			return "", acct.NamePlanOwner(appaccess.QuotaProblem(quota, limits))
		case errors.Is(err, state.ErrConflict) && attempt == 0:
			continue
		case state.ServiceCapacityProblem(err) != nil:
			return "", state.ServiceCapacityProblem(err)
		}
		s.log.Warn("apid: create agent image app", "account_id", acct.ID, "err", err)
		return "", api.ErrCapacity("could not create the image's build app")
	}
}

func (s *server) buildAgentImage(ctx context.Context, acct state.Account, appID string, pack func(path string) error) (string, *api.Problem) {
	unavailable := func(err error) (string, *api.Problem) {
		s.log.Warn("apid: build agent image", "app_id", appID, "err", err)
		return "", api.ErrCapacity("could not start the build of the agent's image")
	}
	if err := os.MkdirAll(spoolRoot(), 0o770); err != nil {
		return unavailable(err)
	}
	path := filepath.Join(spoolRoot(), randomToken(12)+".tar.gz")
	accepted := false
	defer func() {
		if !accepted {
			_ = os.Remove(path)
		}
	}()
	var code *agentimage.CodeError
	var shape *tarball.ShapeError
	switch err := pack(path); {
	case errors.As(err, &code), errors.As(err, &shape):
		return "", api.ErrValidation(err.Error())
	case errors.Is(err, agentstore.ErrDevSourceMissing):
		return "", api.NewProblem(422, api.CodeAgentImageMissing, "Agent image missing", "the build folder is not uploaded; upload it and start the run again")
	case errors.Is(err, agents.ErrImageContext), errors.Is(err, agentimage.ErrNoDockerfile):
		return "", api.ErrValidation(err.Error())
	case err != nil:
		return unavailable(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return unavailable(err)
	}
	res, err := apidsource.Enqueue(ctx, s.store, s.notif, apidsource.EnqueueParams{AppID: appID, Kind: state.DeploymentKindDockerfile,
		SourcePath: path, SourceBytes: info.Size(), DockerfilePath: agentimage.Dockerfile, Scope: api.DefaultEnvScope, LogSpool: spoolRoot(), Log: s.log,
		FullRootfsAllowAuto: api.FullRootfsAllowAutoDefault[acct.Plan], Reason: "Image of a hosted agent", ActorUserID: acct.ID, ActorVia: "api"})
	var prob *api.Problem
	if errors.As(err, &prob) {
		return "", prob
	}
	if err != nil {
		return unavailable(err)
	}
	accepted = true
	return res.DeploymentID, nil
}

// deleteAgentImageApp schedules the build app's deletion; the image's files
// follow the app's grace sweep.
func (s *server) deleteAgentImageApp(ctx context.Context, accountID, appID string) error {
	app, err := s.store.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) || err == nil && app.Status == state.AppDeleted {
		return nil
	}
	if err != nil {
		return err
	}
	if app.ManagedKind != state.AppManagedKindAgentImage || app.AccountID != accountID {
		return fmt.Errorf("app %s does not build an image of this account", appID)
	}
	if _, err := s.store.ScheduleAppDeletion(ctx, app.ID, time.Now().UTC().Add(state.AppDeleteGraceDuration())); err != nil {
		return err
	}
	_ = s.notif.Notify(ctx, db.NotifyAppDelete, fmt.Sprintf(`{"slug":"%s","app_id":"%s"}`, app.Slug, app.ID))
	return nil
}

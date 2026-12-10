// Package buildimagepins pins a project apply's service:<name> build contexts
// to the deployment whose built image each one reads (ADR-20261209221722).
package buildimagepins

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what a Pinner reads for services the apply does not build.
type Store interface {
	ListApps(ctx context.Context, accountID string) ([]state.App, error)
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
}

// Pinner follows one project apply. Its services enqueue in dependency
// order, so a service's build is queued before the builds that read its
// image; Record each one as it is queued.
type Pinner struct {
	store              Store
	accountID, project string
	scope              string
	selected           map[string]bool
	queued             map[string]state.DeploymentDependencyPin
	apps               []state.App
	appsLoaded         bool
}

// New returns a Pinner for an apply of the selected apps into scope.
func New(store Store, accountID, projectID, scope string, selected []state.App) *Pinner {
	p := &Pinner{store: store, accountID: accountID, project: projectID, scope: scope,
		selected: make(map[string]bool, len(selected)), queued: map[string]state.DeploymentDependencyPin{}}
	for _, app := range selected {
		p.selected[strings.ToLower(app.WorkloadName)] = true
	}
	return p
}

// Record notes the deployment the apply queued for app.
func (p *Pinner) Record(app state.App, deploymentID string) {
	p.queued[strings.ToLower(app.WorkloadName)] = state.DeploymentDependencyPin{
		Service: app.WorkloadName, AppID: app.ID, DeploymentID: deploymentID, Kind: state.DependencyPinImage}
}

// Pins returns the image pins of app's build. A refusal is a message for
// the customer; err is an internal failure.
func (p *Pinner) Pins(ctx context.Context, app state.App) (pins []state.DeploymentDependencyPin, refusal string, err error) {
	for _, service := range app.Manifest.DockerfileBuild.ServiceContexts() {
		key := strings.ToLower(service)
		if pin, ok := p.queued[key]; ok {
			pins = append(pins, pin)
			continue
		}
		if p.selected[key] {
			return nil, fmt.Sprintf("service %q, whose image this build reads, did not queue a build; fix it and deploy again", service), nil
		}
		pin, refusal, err := p.servingPin(ctx, service)
		if refusal != "" || err != nil {
			return nil, refusal, err
		}
		pins = append(pins, pin)
	}
	return pins, "", nil
}

// servingPin pins a service the apply leaves unchanged to its live
// deployment in the scope, or else its latest built one; either build kept
// its image.
func (p *Pinner) servingPin(ctx context.Context, service string) (state.DeploymentDependencyPin, string, error) {
	if !p.appsLoaded {
		apps, err := p.store.ListApps(ctx, p.accountID)
		if err != nil {
			return state.DeploymentDependencyPin{}, "", fmt.Errorf("list project apps: %w", err)
		}
		p.apps, p.appsLoaded = apps, true
	}
	for _, app := range p.apps {
		if app.ProjectID != p.project || app.PreviewOfSlug != "" || app.Status == state.AppDeleted || !strings.EqualFold(app.WorkloadName, service) {
			continue
		}
		dep, err := p.store.LiveDeploymentForScope(ctx, app.ID, p.scope)
		if notFound(err) {
			// A base image nothing runs ends its deployment as built
			// (amendment 2).
			built, ok := p.store.(state.BuiltDeploymentStore)
			if !ok {
				break
			}
			if dep, err = built.LatestBuiltDeploymentForScope(ctx, app.ID, p.scope); notFound(err) {
				break
			}
		}
		if err != nil {
			return state.DeploymentDependencyPin{}, "", fmt.Errorf("live deployment of %s: %w", app.Slug, err)
		}
		return state.DeploymentDependencyPin{Service: app.WorkloadName, AppID: app.ID, DeploymentID: dep.ID, Kind: state.DependencyPinImage}, "", nil
	}
	return state.DeploymentDependencyPin{}, fmt.Sprintf("service %q, whose image this build reads, has no live or built deployment here; deploy it too", service), nil
}

func notFound(err error) bool {
	return errors.Is(err, state.ErrNotFound) || errors.Is(err, pgx.ErrNoRows)
}

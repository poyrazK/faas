package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// bridgeAgentPinner is server.deploymentAgents, as the GitHub bridge calls it.
type bridgeAgentPinner func(ctx context.Context, acct state.Account, app state.App, scope string, m *gregalemanifest.Manifest) (json.RawMessage, *api.Problem)

// deploymentAgents returns the agent versions a deployment of m pins
// (ADR-20261223120000 §2). A manifest that declares no agent pins none; a
// deploy whose manifest was not read must keep the pins nil instead, which
// carries the released ones forward.
//
// A preview app's agents belong to its production app, so merging the change
// reuses the version the preview made. The pins stay on the preview app's
// deployment, where they never become the production app's live version.
func (s *server) deploymentAgents(ctx context.Context, acct state.Account, app state.App, scope string, m *gregalemanifest.Manifest) (json.RawMessage, *api.Problem) {
	target := agentstore.DeployTarget{AppID: app.ID, Scope: scope}
	if app.PlatformTenantRequired && declaresAgentTriggers(m) {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest",
			"agents: triggers cannot start runs in an app that requires a platform tenant; remove them")
	}
	if target.Scope == "" {
		target.Scope = api.DefaultEnvScope
	}
	if m != nil && len(m.Agents) > 0 && app.PreviewOfSlug != "" {
		parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
		if err != nil || parent.AccountID != app.AccountID {
			s.log.Warn("agents: read the preview's production app", "app_id", app.ID, "err", err)
			return nil, api.ErrCapacity("could not read the preview's production app")
		}
		target = agentstore.DeployTarget{AppID: parent.ID, Scope: api.DefaultEnvScope, Preview: true}
	}
	return s.agentAPI.ResolveDeployment(ctx, acct, target, m)
}

func declaresAgentTriggers(m *gregalemanifest.Manifest) bool {
	return m != nil && slices.ContainsFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return len(a.Triggers) > 0 })
}

// resolveSourceAgents loads the prompts the manifest's agents name from the
// source archive, relative to the manifest.
func resolveSourceAgents(sourcePath, manifestPath string, m *gregalemanifest.Manifest) error {
	dir := path.Dir(manifestPath)
	var files map[string][]byte
	return m.ResolveAgents(func(file string, limit int) ([]byte, error) {
		if files == nil {
			names := map[string]bool{}
			for _, name := range m.AgentFiles() {
				names[path.Join(dir, name)] = true
			}
			var err error
			if files, err = readSourceFiles(sourcePath, names, limit); err != nil {
				return nil, err
			}
		}
		return files[path.Join(dir, file)], nil
	})
}

// agentPinStatus is the bridge's answer to a refused agents section: githubd
// retries Unavailable and reports the rest on the commit.
func agentPinStatus(p *api.Problem) error {
	if p.Status >= http.StatusInternalServerError {
		return status.Error(codes.Unavailable, "EnqueueBuild: agents: "+p.Detail)
	}
	return status.Error(codes.InvalidArgument, "EnqueueBuild: "+p.Detail)
}

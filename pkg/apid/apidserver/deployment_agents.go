package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// bridgeAgentPinner is server.deploymentAgents, as the GitHub bridge calls it.
type bridgeAgentPinner func(ctx context.Context, acct state.Account, app state.App, scope string, m *gregalemanifest.Manifest) (json.RawMessage, *api.Problem)

// agentsAsCodeCapability is a sub-feature of the agents capability: agents may
// be released to an account that cannot declare them yet.
const agentsAsCodeCapability = "agents-as-code"

// agentSDKCapability is a sub-feature of agents as code: agents written in
// TypeScript (ADR-20261226200000).
const agentSDKCapability = "agent-sdk"

func (s *server) agentSDKAllowed(acct state.Account) bool {
	return s.capGate == nil || s.capGate.Enabled(agentSDKCapability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

// declaredAgents reports whether acct may declare agents, and in code.
func (s *server) declaredAgents(acct state.Account) (declared, code bool) {
	return s.agentsAsCodeAllowed(acct), s.agentSDKAllowed(acct)
}

// agentsAsCodeAllowed reports whether acct may declare agents in gregale.yaml.
func (s *server) agentsAsCodeAllowed(acct state.Account) bool {
	return s.capGate == nil || s.capGate.Enabled(agentsAsCodeCapability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

func (s *server) manifestAgents(acct state.Account) manifestAgents {
	declared, code := s.declaredAgents(acct)
	return manifestAgents{steps: s.agentStepsAllowed(acct), declared: declared, code: code}
}

func (b *githubdBridge) manifestAgents(acct state.Account) manifestAgents {
	allowed := manifestAgents{steps: b.agentSteps != nil && b.agentSteps(acct)}
	if b.declaredAgents != nil {
		allowed.declared, allowed.code = b.declaredAgents(acct)
	}
	return allowed
}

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
			agents.TenantTriggersRefused)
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
	pins, prob := s.agentAPI.ResolveDeployment(ctx, acct, target, m)
	if prob != nil || m == nil || len(m.Agents) == 0 {
		return pins, prob
	}
	return pins, s.agentAPI.BuildSourceImages(ctx, acct, m)
}

// settleAgentsOnlyApp makes the app's kind follow its first source: a source
// with agents_only has no VM and no URL (ADR-20261223120000 §9). An app that
// already has a release keeps its kind, and a source of the other kind is
// refused. A deploy without a manifest, such as an image, is of the other kind.
func settleAgentsOnlyApp(ctx context.Context, store any, app state.App, m *gregalemanifest.Manifest) (state.App, *api.Problem) {
	agentsOnly := m != nil && m.AgentsOnly
	if agentsOnly == (app.Type == state.AppTypeAgents) {
		return app, nil
	}
	refused := func(detail string) (state.App, *api.Problem) {
		return app, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", detail)
	}
	if agentsOnly && app.Type == state.AppTypeFunction {
		return refused("agents_only: this app is a function; deploy the agents to an app of their own")
	}
	settler, ok := store.(state.AgentsOnlyAppStore)
	if !ok {
		return app, api.ErrCapacity("agents_only deploys are unavailable")
	}
	settled, err := settler.SettleAgentsOnlyApp(ctx, app.ID, agentsOnly)
	switch {
	case err == nil:
		return settled, nil
	case !errors.Is(err, state.ErrConflict):
		return app, api.ErrCapacity("could not prepare the app for an agents_only deploy")
	case agentsOnly:
		return refused("agents_only: this app already has a release that runs, or another execution mode; deploy the agents to an app of their own")
	default:
		return refused("this app only releases agents; set agents_only: true, or deploy to another app")
	}
}

func declaresAgentTriggers(m *gregalemanifest.Manifest) bool {
	return m != nil && slices.ContainsFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return len(a.Triggers) > 0 })
}

// resolveSourceAgents loads the prompts the manifest's agents name from the
// source archive, relative to the manifest, and names the content of their
// build folders.
func resolveSourceAgents(sourcePath, manifestPath string, m *gregalemanifest.Manifest) error {
	dir := path.Dir(manifestPath)
	if err := resolveSourceAgentBuilds(sourcePath, dir, m); err != nil {
		return err
	}
	if err := resolveSourceAgentCode(sourcePath, dir, m); err != nil {
		return err
	}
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

func resolveSourceAgentBuilds(sourcePath, dir string, m *gregalemanifest.Manifest) error {
	builds := m.AgentBuilds()
	if len(builds) == 0 {
		return nil
	}
	m.AgentSource = gregalemanifest.AgentSource{Archive: sourcePath, Dir: dir}
	folders := make([]string, len(builds))
	for i, build := range builds {
		folders[i] = m.AgentSource.Path(build)
	}
	f, err := openSpoolFile(sourcePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	found, err := agentimage.ContextDigests(f, folders)
	if err != nil {
		return err
	}
	digests := make(map[string]string, len(builds))
	for i, build := range builds {
		digests[build] = found[folders[i]]
	}
	return m.ResolveAgentBuilds(digests)
}

// resolveSourceAgentCode finds the packages of the agents written in code
// (ADR-20261226200000 §3) and names their content.
func resolveSourceAgentCode(sourcePath, dir string, m *gregalemanifest.Manifest) error {
	files := m.AgentCodeFiles()
	if len(files) == 0 {
		return nil
	}
	m.AgentSource = gregalemanifest.AgentSource{Archive: sourcePath, Dir: dir}
	f, err := openSpoolFile(sourcePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	codes, err := agentimage.Codes(f, dir, files)
	if err != nil {
		return err
	}
	return m.ResolveAgentCode(codes)
}

// agentPinStatus is the bridge's answer to a refused agents section: githubd
// retries Unavailable and reports the rest on the commit.
func agentPinStatus(p *api.Problem) error {
	if p.Status >= http.StatusInternalServerError {
		return status.Error(codes.Unavailable, "EnqueueBuild: agents: "+p.Detail)
	}
	return status.Error(codes.InvalidArgument, "EnqueueBuild: "+p.Detail)
}

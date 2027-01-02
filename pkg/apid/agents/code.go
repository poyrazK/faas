package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Agents written in TypeScript (ADR-20261226200000 §3). A deploy pins a
// version named by its source and starts the build of its image. The build
// writes the agent's settings, and the worker here checks them as the yaml
// section is checked and fills in the version.

// CodeStore is the store side; *agentstore.Store implements it.
type CodeStore interface {
	CodeVersionsToDefine(ctx context.Context, limit int) ([]agentstore.CodeVersion, error)
	DefineCodeVersion(ctx context.Context, v agentstore.CodeVersion, d agentstore.DeployedAgent) error
	RefuseCodeVersion(ctx context.Context, v agentstore.CodeVersion, reason string) error
}

// TenantTriggersRefused is why an app for platform tenants has no triggers.
const TenantTriggersRefused = "agents: triggers cannot start runs in an app that requires a platform tenant; remove them"

// codeAgent is a version whose settings are not known yet.
func (h *Handler) codeAgent(a *gregalemanifest.AgentConfig, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	if !agentimage.ValidDigest(a.CodeSource.Digest) {
		return agentstore.DeployedAgent{}, api.ErrValidation("code: the content of the agent's package is unknown")
	}
	spec, prob := h.versionSpec(api.AgentVersionSpec{PromptTemplate: agentcode.PromptTemplate,
		Harness: api.AgentHarness{Image: agentimage.Ref(a.CodeSource.Digest), Run: agentcode.RunCommand()}}, plan, false)
	if prob != nil {
		return agentstore.DeployedAgent{}, prob
	}
	spec.Code = &agentstore.AgentCode{File: a.Code}
	return agentstore.DeployedAgent{Name: a.Name, Spec: spec}, nil
}

// definedAgent checks the settings that an agent's code gives.
func (h *Handler) definedAgent(name, file, digest string, definition []byte, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	a, d, err := gregalemanifest.ParseAgentDefinition(name, file, definition, plan)
	if err != nil {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	a.PromptText, a.Harness.BuildDigest = agentcode.PromptTemplate, digest
	a.Models = map[string]string{d.Model.Provider: d.Model.Integration}
	declared, prob := h.deployedAgent(&a, plan)
	if prob != nil {
		prob.Detail = fmt.Sprintf("agents.%s: %s", name, prob.Detail)
		return declared, prob
	}
	declared.Spec.Egress = a.Egress
	return declared, nil
}

// packCode writes the build context of an agent in code to path.
func (h *Handler) packCode(archive string, code agentimage.Code, path string) error {
	folder := path + ".src"
	defer func() { _ = os.Remove(folder) }()
	if err := h.ImageBuilds.Narrow(archive, code.Dir, folder); err != nil && !errors.Is(err, agentimage.ErrNoDockerfile) {
		return err
	}
	return writeCodeContext(folder, code, path)
}

func writeCodeContext(folder string, code agentimage.Code, path string) error {
	in, err := os.Open(folder) //nolint:forbidigo // the API server wrote it to its own spool.
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(path) //nolint:forbidigo // the API server chose the path in its own spool.
	if err != nil {
		return err
	}
	return errors.Join(code.WriteContext(in, out), out.Close())
}

// RunCodeVersions fills in versions whose image is built until ctx ends.
// Replicas may do the same work twice: a version is defined once.
func (h *Handler) RunCodeVersions(ctx context.Context) {
	store, ok := h.Store.(CodeStore)
	if !ok || h.Account == nil || h.App == nil {
		return
	}
	ticker := time.NewTicker(api.AgentTestPoll)
	defer ticker.Stop()
	for {
		h.defineCodeVersions(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) defineCodeVersions(ctx context.Context, store CodeStore) {
	versions, err := store.CodeVersionsToDefine(ctx, api.AgentTestBatch)
	if err != nil {
		if ctx.Err() == nil {
			h.Log.Warn("agents: list versions in code", slog.Any("err", err))
		}
		return
	}
	for _, v := range versions {
		if err := h.defineCodeVersion(ctx, store, v); err != nil && ctx.Err() == nil {
			h.Log.Warn("agents: define version in code", slog.String("agent_id", v.AgentID), slog.Int("version", v.Version), slog.Any("err", err))
		}
	}
}

// appProblem refuses settings that the agent's app cannot have.
func appProblem(app state.App, d agentstore.DeployedAgent) *api.Problem {
	if app.PlatformTenantRequired && len(d.Spec.Triggers) > 0 {
		return api.ErrValidation(TenantTriggersRefused)
	}
	if app.Type == state.AppTypeAgents {
		for _, c := range d.Spec.OutcomeChecks {
			if c.SQL != nil || c.HTTP != nil {
				return api.ErrValidation(fmt.Sprintf("agents.%s: %s", d.Name, gregalemanifest.ErrAgentsOnlyCheck))
			}
		}
	}
	return nil
}

// defineCodeVersion fills in one version, or records why its settings cannot
// be used. An error that is not about the settings leaves it for the next pass.
func (h *Handler) defineCodeVersion(ctx context.Context, store CodeStore, v agentstore.CodeVersion) error {
	acct, err := h.Account(ctx, v.AccountID)
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	digest, _ := agentimage.Digest(v.Image)
	declared, prob := h.definedAgent(v.Agent, v.Code.File, digest, []byte(v.Definition), acct.Plan)
	if prob == nil {
		prob = h.releaseProblem(acct, declared.Spec)
	}
	if prob == nil && len(declared.Spec.Triggers)+len(declared.Spec.OutcomeChecks) > 0 {
		app, err := h.App(ctx, v.Code.AppID)
		if err != nil {
			return fmt.Errorf("read app: %w", err)
		}
		prob = appProblem(app, declared)
	}
	if prob == nil {
		if err := store.DefineCodeVersion(ctx, v, declared); err != nil {
			if prob = h.problem(acct, "agent.define", err); prob.Status >= http.StatusInternalServerError {
				return err
			}
		}
	}
	if prob != nil {
		return store.RefuseCodeVersion(ctx, v, prob.Detail)
	}
	return nil
}

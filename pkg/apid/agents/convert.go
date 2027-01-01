package agents

import (
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func agentJSON(a agentstore.Agent, latest *agentstore.Version) api.Agent {
	out := api.Agent{ID: a.ID, Name: a.Name, Description: a.Description, LatestVersion: a.LatestVersion,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, AppID: a.AppID}
	if latest != nil {
		v := versionJSON(*latest)
		out.Version = &v
	}
	return out
}

func versionJSON(v agentstore.Version) api.AgentVersion {
	h := v.Harness
	pause := !v.NoModelWaitPause
	policy := v.CapabilityPolicy
	if policy == nil && h.Preset != "" {
		// A preset version without a policy reaches only its models; {} says
		// so, and a copy of this body sent back keeps it (step 7).
		policy = &api.AgentCapabilityPolicy{}
	}
	return api.AgentVersion{
		Version: v.Version,
		AgentVersionSpec: api.AgentVersionSpec{
			Harness:        api.AgentHarness{Preset: h.Preset, Image: h.Image, Run: h.Run, Models: h.Models},
			PromptTemplate: v.PromptTemplate, RAMMB: v.RAMMB, TimeoutSec: v.TimeoutSec,
			Integrations: v.Integrations, AIBudgetMillicents: v.AIBudgetMillicents, Deliveries: deliveriesJSON(v.Deliveries),
			PauseDuringModelCalls: &pause, CapabilityPolicy: policy, RecordContent: v.RecordContent,
			KeepWorkspace: v.KeepWorkspace, LoopLimit: v.LoopLimit, Checkpoints: v.Checkpoints, Memory: v.Memory, Scoring: v.Scoring, ResultSchema: v.ResultSchema, Fanout: v.Fanout, OutcomeChecks: v.OutcomeChecks,
		},
		CreatedAt: v.CreatedAt,
	}
}

func deliveriesJSON(ds []agentstore.Delivery) []api.AgentDelivery {
	var out []api.AgentDelivery
	for _, d := range ds {
		out = append(out, api.AgentDelivery{Type: d.Type, Field: d.Field, Bucket: d.Bucket, Prefix: d.Prefix})
	}
	return out
}

func outputsJSON(o agentstore.Outputs) api.AgentRunOutputs {
	out := api.AgentRunOutputs{Result: o.Result, Files: []api.AgentOutputFile{}, LogTail: o.LogTail, LogTruncated: o.LogTruncated,
		Deliveries: o.Deliveries}
	for _, f := range o.Files {
		out.Files = append(out.Files, api.AgentOutputFile{Name: f.Name, Size: f.Size, SHA256: f.SHA256})
	}
	return out
}

func runJSON(r agentstore.Run) api.AgentRun {
	out := api.AgentRun{
		ID: r.ID, Agent: r.AgentName, AgentID: r.AgentID, AgentVersion: r.AgentVersion, Tenant: r.TenantID,
		Trigger: r.Trigger, DedupeKey: r.DedupeKey, State: r.State, RAMMB: r.RAMMB, TimeoutSec: r.TimeoutSec,
		Attempt: r.Attempt, CancelRequestedAt: r.CancelRequestedAt, QueuedAt: r.QueuedAt,
		StartedAt: r.StartedAt, RunningAt: r.RunningAt, FinishedAt: r.FinishedAt, NoResult: r.NoResult,
	}
	if r.OutcomeCode != "" {
		out.Outcome = &api.AgentRunOutcome{Code: r.OutcomeCode, Message: r.OutcomeMessage}
	}
	if c := r.Checkout; c != nil {
		out.Checkout = &api.AgentCheckout{Repository: c.Repository, Commit: c.Commit, InstallationID: c.InstallationID}
	}
	if c := r.Context; c != nil {
		out.Context = c.Name
		if c.Version > 0 {
			out.Context += "@" + strconv.Itoa(c.Version)
		}
	}
	if g := r.GitHub; g != nil {
		out.GitHub = &api.AgentGitHubTarget{Repository: g.Repository, Number: g.Number, InstallationID: g.InstallationID}
	}
	if c := r.Caller; c != nil {
		out.Caller = &api.AgentRunCaller{TraceID: c.TraceID, SpanID: c.SpanID}
	}
	out.ContinuedFromStep = r.ContinuedFromStep
	out.OutcomeCheckStatus = r.CheckStatus
	out.ContinuedFrom, out.Workspace = r.ContinuedFrom, workspaceJSON(r.Workspace, time.Now())
	out.Fanout, out.FanoutMember = fanoutJSON(r.Fanout), r.Member
	out.Script = runScriptJSON(r)
	return out
}

// checkpointsJSON is nil for a run that took no checkpoints, or whose
// checkpoints are gone.
func checkpointsJSON(s agentstore.RunSteps) *api.AgentRunCheckpoints {
	if len(s.Steps) == 0 && s.Stopped == "" {
		return nil
	}
	out := &api.AgentRunCheckpoints{Steps: s.Steps, Stopped: s.Stopped}
	if len(s.Steps) == 0 {
		out.Steps = []int{}
		return out
	}
	expires := s.ExpiresAt
	out.ExpiresAt = &expires
	return out
}

func workspaceJSON(w *agentstore.Workspace, now time.Time) *api.AgentRunWorkspace {
	switch {
	case w == nil:
		return nil
	case !w.Kept:
		return &api.AgentRunWorkspace{Status: api.AgentRunWorkspaceNotKept, Reason: w.Reason}
	case !now.Before(w.ExpiresAt):
		return &api.AgentRunWorkspace{Status: api.AgentRunWorkspaceExpired}
	}
	expires := w.ExpiresAt
	return &api.AgentRunWorkspace{Status: api.AgentRunWorkspaceKept, Bytes: w.Bytes, Session: w.Session, ExpiresAt: &expires}
}

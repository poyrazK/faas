package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// apidLoopbackDefault is apid's loopback listener on the control plane,
// where outboundd runs.
const apidLoopbackDefault = "http://127.0.0.1:8081"

// capabilityTools are the capability gateway's tools (ADR-20261027090016
// §1, amendment 4). Each reads its own switch; a tool that is off is never
// listed.
//
// FAAS_OUTBOUND_AGENT_WEB_FETCH=1 lists web_fetch (amendment 1). Its
// fetches leave from this host, so it stays off in production until they
// leave from an agent egress address.
//
// FAAS_OUTBOUND_AGENT_TOOL_BROWSE=1 lists gregale_browse (amendment 4,
// rollout step 4). apid admits each call as a browser sandbox task at
// FAAS_OUTBOUND_APID_URL, and the page loads from the task's own egress.
//
// FAAS_OUTBOUND_AGENT_TOOL_BROWSER=1 lists gregale_browser (rollout step
// 5): apid admits a session the run owns, and each action on it.
//
// FAAS_OUTBOUND_AGENT_TOOL_SANDBOX=1 lists gregale_sandbox the same way;
// apid's FAAS_AGENT_SANDBOX_TOOL must be on too.
//
// FAAS_OUTBOUND_AGENT_TOOL_DESKTOP=1 lists gregale_desktop the same way;
// apid's desktops (FAAS_SANDBOX_DESKTOP_BASE) must be on too. The gateway
// reads each action's screenshot from apid and returns it in the result.
func capabilityTools(getenv func(string) string, pool *pgxpool.Pool, log *slog.Logger) ([]outbound.CapabilityTool, error) {
	on := func(name string) bool { return strings.TrimSpace(getenv(name)) == "1" }
	webFetch := &outbound.WebFetch{On: on("FAAS_OUTBOUND_AGENT_WEB_FETCH")}
	if webFetch.On && pool != nil {
		runs, err := outbound.NewPostgresAgentRuns(pool)
		if err != nil {
			return nil, err
		}
		webFetch.OwnHost = (&outbound.AppHosts{Runs: runs, Domain: getenv("FAAS_APPS_DOMAIN")}).Owns
	}
	if webFetch.On {
		log.Info("capability gateway: web_fetch is on")
	}
	browse := &outbound.AgentToolBrowse{On: on("FAAS_OUTBOUND_AGENT_TOOL_BROWSE")}
	browser := &outbound.AgentToolBrowser{On: on("FAAS_OUTBOUND_AGENT_TOOL_BROWSER")}
	sandbox := &outbound.AgentToolSandbox{On: on("FAAS_OUTBOUND_AGENT_TOOL_SANDBOX")}
	desktop := &outbound.AgentToolDesktop{On: on("FAAS_OUTBOUND_AGENT_TOOL_DESKTOP")}
	if browse.On || browser.On || sandbox.On || desktop.On {
		base := outboundApidURL(getenv)
		apid, err := outbound.NewApidAgentTools(base)
		if err != nil {
			return nil, fmt.Errorf("outboundd: FAAS_OUTBOUND_APID_URL: %w", err)
		}
		sessions := runSandboxTasks{store: agentstore.New(pool)}
		apid.RunLive = sessions.RunLive
		browse.Apid, browse.Tasks = apid, sessions
		browser.Apid, browser.Actions = apid, sessions
		sandbox.Apid, sandbox.Actions = apid, sessions
		desktop.Apid, desktop.Actions, desktop.Shots = apid, sessions, apid
		log.Info("capability gateway: catalog tools are on", "gregale_browse", browse.On, "gregale_browser", browser.On,
			"gregale_sandbox", sandbox.On, "gregale_desktop", desktop.On, "apid", base)
	}
	return []outbound.CapabilityTool{webFetch, browse, browser, sandbox, desktop}, nil
}

// largeResultsEnabled is the operator's switch for shortening large tool
// results (ADR-20261027090016 amendment 6). Off by default.
func largeResultsEnabled(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("FAAS_OUTBOUND_AGENT_LARGE_RESULTS")) == "1"
}

// runSandboxTasks adapts the agents store's task sessions, and the sessions
// a run opened, to the gateway's catalog tools.
type runSandboxTasks struct{ store *agentstore.Store }

func (r runSandboxTasks) RunSandboxTask(ctx context.Context, run outbound.AgentRunIdentity, sandboxID string) (agenttools.BrowseTaskEnd, bool, error) {
	task, err := r.store.RunSandboxTask(ctx, run.AccountID, run.RunID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return agenttools.BrowseTaskEnd{}, false, fmt.Errorf("the run admitted no task %s", sandboxID)
	}
	if err != nil {
		return agenttools.BrowseTaskEnd{}, false, err
	}
	return agenttools.BrowseTaskEnd{SandboxID: sandboxID, URL: task.URL, ExitCode: task.ExitCode, Output: task.Output,
		OutcomeCode: task.OutcomeCode, OutcomeMessage: task.OutcomeMessage}, task.Ended(), nil
}

// RunLive says whether the run is still running under the call's lease, as
// apid checks it, so a 404 from apid for a live run reads as apid's missing
// route rather than the run's end.
func (r runSandboxTasks) RunLive(ctx context.Context, run api.AgentRunToolCaller) (bool, error) {
	_, live, err := r.store.RunCapabilityPolicy(ctx, agentstore.RunCaller{AccountID: run.AccountID, RunID: run.RunID,
		LeaseToken: run.LeaseToken, TenantID: run.TenantID, AgentID: run.AgentID, AgentVersion: run.AgentVersion})
	return live, err
}

func (r runSandboxTasks) RunSandboxAction(ctx context.Context, run outbound.AgentRunIdentity, sandboxID string, seq int) (agenttools.ActionEnd, bool, error) {
	end, done, err := r.store.RunSandboxAction(ctx, run.AccountID, run.RunID, sandboxID, seq)
	if errors.Is(err, agentstore.ErrNotFound) {
		return agenttools.ActionEnd{}, false, fmt.Errorf("the run has no action %d on session %s", seq, sandboxID)
	}
	if err != nil {
		return agenttools.ActionEnd{}, false, err
	}
	return agenttools.ActionEnd{SessionID: sandboxID, Kind: end.Kind, Seq: seq, ExitCode: end.ExitCode, Output: end.Output,
		OutcomeCode: end.OutcomeCode, ScaleFrom: end.Args.ScaleFrom, AskedScreenshot: end.Args.Screenshot,
		ScreenshotBytes: end.ScreenshotBytes}, done, nil
}

// RunSessionOfCall is the session the run's opening call admitted, if apid
// linked one; the gateway closes it when it lost the open's answer.
func (r runSandboxTasks) RunSessionOfCall(ctx context.Context, run outbound.AgentRunIdentity, callID string) (string, bool, error) {
	id, err := r.store.RunSandboxSessionOfCall(ctx, run.AccountID, run.RunID, callID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return "", false, nil
	}
	return id, err == nil, err
}

// Independent of the direct web_fetch rollout.
func webSearchEnabled() bool { return strings.TrimSpace(os.Getenv("FAAS_AGENT_WEB_SEARCH")) == "1" }

// MCP servers that agent versions connect to (ADR-20261027090017).
func agentConnectionsEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_OUTBOUND_AGENT_CONNECTIONS")) == "1"
}

// agentCallerToolsEnabled offers runs the tools their account's own code
// answers (ADR-20261227160000 §2).
func agentCallerToolsEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_OUTBOUND_AGENT_CALLER_TOOLS")) == "1"
}

// agentMemoryEnabled reads finished agent runs for facts to remember and
// lists gregale_search_memory (ADR-20261224201500).
func agentMemoryEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_OUTBOUND_AGENT_MEMORY")) == "1"
}

// sandboxSelfServiceEnabled passes sessions' actions on themselves to apid
// (ADR-20270101160500 §5).
func sandboxSelfServiceEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_SANDBOX_SELF_SERVICE")) == "1"
}

// outboundApidURL is apid's address for the gateway's host-to-host calls.
func outboundApidURL(getenv func(string) string) string {
	if base := strings.TrimSpace(getenv("FAAS_OUTBOUND_APID_URL")); base != "" {
		return base
	}
	return apidLoopbackDefault
}

// sandboxMCPEnabled lets sandbox sessions call the account's MCP servers they
// were created with (ADR-20261231093237).
func sandboxMCPEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_SANDBOX_MCP")) == "1"
}

// agentScoringEnabled grades a sample of finished agent runs
// (ADR-20261222121500 amendment 8).
func agentScoringEnabled() bool {
	return strings.TrimSpace(os.Getenv("FAAS_OUTBOUND_AGENT_SCORING")) == "1"
}

package main

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/sched"
)

// agentRunArch is the agent pool's architecture: images/agent-base is
// published for linux/amd64 only.
const agentRunArch = "amd64"

// agentRunnerFromEnv builds the ADR-20261027090010 agent runner when this schedd's
// agent_runs switch is on. Off (the default) returns nil; on with an
// incomplete configuration is a startup error, so a half-configured node
// never admits runs it cannot boot.
func agentRunnerFromEnv(engine *sched.Engine, router *sched.VMMRouter, snapshots sched.SandboxSnapshotStore, reg prometheus.Registerer, getenv func(string) string) (*sched.AgentRunner, error) {
	if strings.TrimSpace(getenv("FAAS_SCHEDD_AGENT_RUNS")) != "1" {
		return nil, nil
	}
	cfg := agentRunConfigFromEnv(getenv)
	cfg.SandboxSnapshotStore = snapshots
	if cfg.SandboxLiveMove && reg != nil {
		cfg.SandboxMoveMetrics = sched.NewSandboxMoveMetrics(reg)
	}
	runner, err := sched.NewAgentRunner(engine, router, cfg)
	if err != nil {
		return nil, fmt.Errorf("schedd: FAAS_SCHEDD_AGENT_RUNS=1 needs FAAS_SCHEDD_AGENT_RUN_NODES: %w", err)
	}
	return runner, nil
}

// agentRunConfigFromEnv reads the agent runner's configuration. The drives
// default to where an agent-pool imaged stages them (FAAS_AGENT_BASE_REF);
// the key variables override them, as the metal tests do with local files.
func agentRunConfigFromEnv(getenv func(string) string) sched.AgentRunConfig {
	cfg := sched.AgentRunConfig{
		BaseKey:  strings.TrimSpace(getenv("FAAS_SCHEDD_AGENT_RUN_BASE_KEY")),
		LayerKey: strings.TrimSpace(getenv("FAAS_SCHEDD_AGENT_RUN_LAYER_KEY")),
		Nodes:    strings.Split(getenv("FAAS_SCHEDD_AGENT_RUN_NODES"), ","),
		// ADR-20261027090010 §2: preset snapshots, captured per node and machine shape.
		Snapshots: strings.TrimSpace(getenv("FAAS_SCHEDD_AGENT_RUN_SNAPSHOTS")) == "1",
		// ADR-20261027090012 §1: mark eligible runs for vmmd's model-wait pause.
		WaitPause: strings.TrimSpace(getenv("FAAS_SCHEDD_AGENT_WAIT_PAUSE")) == "1",
	}
	if cfg.BaseKey == "" {
		cfg.BaseKey = sched.BaseKeyForArch(sched.AgentRunBaseRuntime, agentRunArch)
	}
	if cfg.LayerKey == "" {
		cfg.LayerKey = sched.AgentRunLayerKeyForArch(agentRunArch)
	}
	// ADR-20261027090013: sandbox sessions, off unless their own switch is on.
	if strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOXES")) == "1" {
		cfg.SandboxLayerKey = strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_LAYER_KEY"))
		if cfg.SandboxLayerKey == "" {
			cfg.SandboxLayerKey = sched.SandboxLayerKeyForArch(agentRunArch)
		}
		// ADR-20261122132055 amendment "adoption across a vmmd restart",
		// step 3: ephemeral sessions survive a lost stream, off unless asked.
		cfg.SandboxEphemeralDetach = strings.TrimSpace(getenv("FAAS_SANDBOX_EPHEMERAL_DETACH")) == "1"
		// ADR-20270101161500: sessions leave a draining node while they run,
		// off unless asked.
		cfg.SandboxLiveMove = strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_LIVE_MOVE")) == "1"
		// ADR-20261027090013 §12: warm session snapshots, off unless asked.
		cfg.SandboxSnapshots = strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_SNAPSHOTS")) == "1"
		// ADR-20261122132055 §5: the agent-pool nodes that take large shapes.
		if large := strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_LARGE_NODES")); large != "" {
			cfg.LargeNodes = strings.Split(large, ",")
		}
		// ADR-20261128180407 amendment 2: platform bases preset sessions
		// may boot in place of the agent base.
		if names := strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_BASES")); names != "" {
			var unknown []string
			cfg.SandboxBases, unknown = sched.SandboxBaseKeysForArch(strings.Split(names, ","), agentRunArch)
			if len(unknown) > 0 {
				slog.Warn("schedd: FAAS_SCHEDD_SANDBOX_BASES names unknown bases; sessions naming them are refused", "unknown", unknown)
			}
			// Bases are node-local: the nodes whose imaged stages them.
			if nodes := strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_BASE_NODES")); nodes != "" {
				cfg.SandboxBaseNodes = strings.Split(nodes, ",")
			} else {
				slog.Warn("schedd: FAAS_SCHEDD_SANDBOX_BASES is set without FAAS_SCHEDD_SANDBOX_BASE_NODES; base sessions are refused")
			}
		}
		// ADR-20261128180407 amendment 2 §5: shapes kept warm on every node.
		if prewarm := strings.TrimSpace(getenv("FAAS_SCHEDD_SANDBOX_PREWARM")); prewarm != "" {
			shapes, err := sched.ParseSandboxPrewarm(prewarm)
			if err != nil {
				slog.Warn("schedd: FAAS_SCHEDD_SANDBOX_PREWARM is invalid; nothing is prewarmed", "err", err)
			}
			cfg.SandboxPrewarm = shapes
		}
	}
	return cfg
}

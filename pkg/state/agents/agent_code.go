// adr: 20261226200000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// AgentCode is where the settings of a version written in code come from: the
// agent's file, and the app and scope its names are looked up in.
type AgentCode struct{ File, AppID, Scope string }

// CodeVersion is a version whose image is built and whose settings are to be
// read from what the build wrote.
type CodeVersion struct {
	AgentID, AccountID, Agent string
	Version                   int
	Code                      AgentCode
	// Image is the version's image reference.
	Image string
	// Definition is the build's output, so it is untrusted.
	Definition string
	// BundleDigest names the program and its settings.
	BundleDigest string
	PendingSince time.Time
}

// CodeSettings is a pinned version whose settings are not known. Error says
// why they were refused; it is empty while they are awaited.
type CodeSettings struct{ Agent, Error string }

// codeVersion returns the version of an agent written in code for its
// content, adding it without its settings when it is new. A version whose
// settings were refused is tried again: the integration it lacked may exist.
func (s *Store) codeVersion(ctx context.Context, tx pgx.Tx, t DeployTarget, agent Agent, spec VersionSpec) (int, error) {
	code := AgentCode{File: spec.Code.File, AppID: t.AppID, Scope: t.Scope}
	spec.Code = &code
	version, err := s.deployedVersion(ctx, tx, t.AccountID, agent, spec)
	if err != nil {
		return 0, err
	}
	if version > agent.LatestVersion {
		err = s.q.InsertAgentCodeVersion(ctx, tx, sqlc.InsertAgentCodeVersionParams{AgentID: agent.ID, Version: int32(version), AccountID: t.AccountID,
			AppID: code.AppID, Scope: code.Scope, File: code.File, Preview: t.Preview})
	} else {
		err = s.q.RetryAgentCodeVersion(ctx, tx, sqlc.RetryAgentCodeVersionParams{AgentID: agent.ID, Version: int32(version)})
	}
	if err != nil {
		return 0, fmt.Errorf("record version in code: %w", err)
	}
	if !t.Preview {
		if err := s.q.ReleaseAgentCodeVersion(ctx, tx, sqlc.ReleaseAgentCodeVersionParams{AgentID: agent.ID, Version: int32(version)}); err != nil {
			return 0, fmt.Errorf("describe agent in code: %w", err)
		}
	}
	return version, nil
}

// SetImageDefinition records what the build of an app that builds an agent's
// image wrote about the agent.
func (s *Store) SetImageDefinition(ctx context.Context, appID string, d agentcode.Definition) error {
	n, err := s.q.SetAgentImageDefinition(ctx, s.pool, sqlc.SetAgentImageDefinitionParams{AppID: appID, Definition: d.JSON, BundleDigest: d.BundleDigest})
	if err != nil {
		return fmt.Errorf("record agent definition: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

// CodeVersionsToDefine lists versions that wait for their settings.
func (s *Store) CodeVersionsToDefine(ctx context.Context, limit int) ([]CodeVersion, error) {
	rows, err := s.q.AgentCodeVersionsToDefine(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list versions in code: %w", err)
	}
	out := make([]CodeVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, CodeVersion{AgentID: r.AgentID, AccountID: r.AccountID, Agent: r.AgentName, Version: int(r.Version),
			Code: AgentCode{File: r.File, AppID: r.AppID, Scope: r.Scope}, Image: r.HarnessImage.String, Definition: r.Definition,
			BundleDigest: r.BundleDigest, PendingSince: r.PendingSince.Time})
	}
	return out, nil
}

// DefineCodeVersion writes the settings of a version, once. Its content never
// changes after that. Doing it again, or from two replicas, changes nothing.
func (s *Store) DefineCodeVersion(ctx context.Context, v CodeVersion, d DeployedAgent) error {
	return s.locked(ctx, v.AccountID, func(tx pgx.Tx) error {
		preview, err := s.q.DefineAgentCodeVersion(ctx, tx, sqlc.DefineAgentCodeVersionParams{AgentID: v.AgentID, Version: int32(v.Version),
			BundleDigest: v.BundleDigest, Description: d.Description})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("define version in code: %w", err)
		}
		if err := s.resolveNames(ctx, tx, DeployTarget{AccountID: v.AccountID, AppID: v.Code.AppID, Scope: v.Code.Scope}, &d); err != nil {
			return err
		}
		p, err := s.versionParams(ctx, tx, v.AccountID, d.Spec)
		if err != nil {
			return err
		}
		if err := s.q.UpdateAgentVersionSettings(ctx, tx, sqlc.UpdateAgentVersionSettingsParams{AgentID: v.AgentID, AccountID: v.AccountID, Version: int32(v.Version),
			HarnessRun: p.HarnessRun, HarnessModels: p.HarnessModels, PromptTemplate: p.PromptTemplate, RamMb: p.RamMb, TimeoutSec: p.TimeoutSec,
			ModelIntegrations: p.ModelIntegrations, AiBudgetMillicents: p.AiBudgetMillicents, Deliveries: p.Deliveries,
			PauseDuringModelCalls: p.PauseDuringModelCalls, CapabilityPolicy: p.CapabilityPolicy, RecordContent: p.RecordContent, KeepWorkspace: p.KeepWorkspace,
			Checkpoints: p.Checkpoints, LoopLimit: p.LoopLimit, Memory: p.Memory, Scoring: p.Scoring, Fanout: p.Fanout, OutcomeChecks: p.OutcomeChecks, Egress: p.Egress, Triggers: p.Triggers, Tests: p.Tests, ResultSchema: p.ResultSchema, Rollout: p.Rollout}); err != nil {
			return fmt.Errorf("write version settings: %w", err)
		}
		if preview {
			return nil
		}
		if err := s.q.SetAgentDescription(ctx, tx, sqlc.SetAgentDescriptionParams{AgentID: v.AgentID, AccountID: v.AccountID, Description: d.Description}); err != nil {
			return fmt.Errorf("write agent description: %w", err)
		}
		return nil
	})
}

// RefuseCodeVersion records why a version's settings cannot be used. It does
// nothing when a newer deploy asked for the version again.
func (s *Store) RefuseCodeVersion(ctx context.Context, v CodeVersion, reason string) error {
	if reason == "" {
		return errors.New("agents: a refused version needs a reason")
	}
	if err := s.q.RefuseAgentCodeVersion(ctx, s.pool, sqlc.RefuseAgentCodeVersionParams{AgentID: v.AgentID, Version: int32(v.Version), Error: reason,
		PendingSince: pgtype.Timestamptz{Time: v.PendingSince, Valid: true}}); err != nil {
		return fmt.Errorf("refuse version in code: %w", err)
	}
	return nil
}

// ExposedSecrets are the secrets whose values an agent's code gets, named as
// api.AgentSecret.String does.
type ExposedSecrets struct {
	Agent   string
	Secrets []string
}

// DeploymentExposedSecrets lists them for the versions a deployment pins.
func (s *Store) DeploymentExposedSecrets(ctx context.Context, deploymentID string) ([]ExposedSecrets, error) {
	rows, err := s.q.DeploymentAgentExposedSecrets(ctx, s.pool, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list exposed secrets of agents: %w", err)
	}
	out := make([]ExposedSecrets, 0, len(rows))
	for _, r := range rows {
		var egress api.AgentEgress
		if err := json.Unmarshal(r.Egress, &egress); err != nil {
			return nil, fmt.Errorf("read the network settings of agent %s: %w", r.AgentName, err)
		}
		exposed := ExposedSecrets{Agent: r.AgentName}
		for _, secret := range egress.Exposed() {
			exposed.Secrets = append(exposed.Secrets, secret.String())
		}
		out = append(out, exposed)
	}
	return out, nil
}

// DeploymentCode lists the versions a deployment pins whose settings are not
// known.
func (s *Store) DeploymentCode(ctx context.Context, deploymentID string) ([]CodeSettings, error) {
	rows, err := s.q.DeploymentAgentCode(ctx, s.pool, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list agents in code: %w", err)
	}
	out := make([]CodeSettings, 0, len(rows))
	for _, r := range rows {
		out = append(out, CodeSettings{Agent: r.AgentName, Error: r.Error})
	}
	return out, nil
}

// adr: 20261218233807
package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SuiteTrial is a run of an agent for a context suite (ADR-20261218233807
// §7.3): the agent with one version of a package, on a task or a saved case.
type SuiteTrial struct {
	AccountID, Agent string
	// Version is the agent's version; 0 takes the released one.
	Version int
	// Case is what the run starts from. Prompt is set instead for a task that
	// is no case of the agent.
	Case   api.AgentTest
	Prompt *string
	// Context is the agent context whose drives the run gets; nil gives it
	// Package at PackageVersion in its model calls, as a binding would.
	Context        *RunContext
	Package        string
	PackageVersion int
	// Key makes a second start return the first one's run.
	Key    string
	Limits AdmitLimits
}

// SuiteAgent is the version of an active agent that suites run, with its test
// cases: the released one of an agent an app manages, else the latest.
func (s *Store) SuiteAgent(ctx context.Context, accountID, name string) (version int, cases []api.AgentTest, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		if version, err = s.suiteVersion(ctx, tx, accountID, agent); err != nil {
			return err
		}
		v, err := s.version(ctx, tx, accountID, agent.ID, version)
		cases = v.Tests
		return err
	})
	return version, cases, err
}

func (s *Store) suiteVersion(ctx context.Context, tx pgx.Tx, accountID string, agent Agent) (int, error) {
	if agent.AppID == "" {
		return agent.LatestVersion, nil
	}
	app, err := s.managingApp(ctx, tx, accountID, agent)
	if err != nil {
		return 0, err
	}
	if app == "" {
		return 0, ErrNotReleased
	}
	return s.releasedVersion(ctx, tx, agent)
}

// StartSuiteTrial admits a trial's run, or returns the one already started
// with its key. Like a release test it belongs to the hidden agent of dev
// runs: it delivers nothing and has only the tools its case allows.
func (s *Store) StartSuiteTrial(ctx context.Context, t SuiteTrial) (run Run, existing bool, err error) {
	var id string
	err = s.locked(ctx, t.AccountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, t.AccountID, t.Agent)
		if err != nil {
			return err
		}
		if t.Version == 0 {
			if t.Version, err = s.suiteVersion(ctx, tx, t.AccountID, agent); err != nil {
				return err
			}
		}
		agentID, number, err := s.testVersion(ctx, tx, t.AccountID, agent.ID, t.Agent, t.Version, t.Case.AllowTools)
		if err != nil {
			return err
		}
		found, err := s.q.FindDedupedRun(ctx, tx, sqlc.FindDedupedRunParams{AgentID: agentID, TenantID: optText(""), DedupeKey: t.Key})
		if err == nil {
			id, existing = found, true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find suite trial's run: %w", err)
		}
		admission := testAdmission(t.AccountID, t.Agent, t.Case, t.Limits)
		admission.Prompt, admission.Context, admission.DedupeKey = t.Prompt, t.Context, t.Key
		if id, err = s.admitVersion(ctx, tx, admission, agentID, number, Offer{}); err != nil || t.Context != nil {
			return err
		}
		if err := s.q.PinRunPackage(ctx, tx, sqlc.PinRunPackageParams{RunID: id, Package: t.Package, Version: int32(t.PackageVersion)}); err != nil {
			return fmt.Errorf("pin the run's package: %w", err)
		}
		return nil
	})
	if err != nil {
		return Run{}, false, err
	}
	run, err = s.Run(ctx, t.AccountID, id)
	return run, existing, err
}

// adr: 20261223120000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ReleaseTest is a case that waits for a worker.
type ReleaseTest struct {
	ID, DeploymentID, AccountID, AgentID string
	Agent, Case, State, RunID            string
	Version, Attempt                     int
	CreatedAt                            time.Time
	// Wanted is false once the deployment failed, ended or went live.
	Wanted bool
}

// QueueReleaseTests queues the test cases of the versions a deployment pins
// and returns the deployment's cases with their states. imaged calls it each
// time it looks at the gate, so queuing again changes nothing.
func (s *Store) QueueReleaseTests(ctx context.Context, deploymentID string) ([]api.DeploymentAgentTest, error) {
	if err := s.q.QueueDeploymentAgentTests(ctx, s.pool, deploymentID); err != nil {
		return nil, fmt.Errorf("queue agent tests: %w", err)
	}
	return s.ReleaseTests(ctx, deploymentID)
}

// ReleaseTests lists a deployment's test cases.
func (s *Store) ReleaseTests(ctx context.Context, deploymentID string) ([]api.DeploymentAgentTest, error) {
	rows, err := s.q.ListDeploymentAgentTests(ctx, s.pool, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list agent tests: %w", err)
	}
	out := make([]api.DeploymentAgentTest, 0, len(rows))
	for _, r := range rows {
		t := api.DeploymentAgentTest{Agent: r.AgentName, Version: int(r.AgentVersion), Name: r.CaseName, Advisory: r.Advisory,
			State: r.State, Attempt: int(r.Attempt), RunID: r.RunID, Detail: r.Detail, ModelSpendMillicents: r.SpentMillicents}
		if r.FinishedAt.Valid {
			t.FinishedAt = &r.FinishedAt.Time
		}
		out = append(out, t)
	}
	return out, nil
}

// ClaimReleaseTests takes cases that are due. They are due again after lease,
// so a worker that dies loses none.
func (s *Store) ClaimReleaseTests(ctx context.Context, lease time.Duration, limit int) ([]ReleaseTest, error) {
	rows, err := s.q.ClaimDueAgentTests(ctx, s.pool, sqlc.ClaimDueAgentTestsParams{LeaseSeconds: int32(lease / time.Second), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim agent tests: %w", err)
	}
	out := make([]ReleaseTest, 0, len(rows))
	for _, r := range rows {
		out = append(out, ReleaseTest{ID: r.ID, DeploymentID: r.DeploymentID, AccountID: r.AccountID, AgentID: r.AgentID,
			Agent: r.AgentName, Case: r.CaseName, State: r.State, RunID: r.RunID, Version: int(r.AgentVersion), Attempt: int(r.Attempt),
			CreatedAt: r.CreatedAt.Time, Wanted: r.Wanted})
	}
	return out, nil
}

// ReleaseTestCase reads the case from the version it tests.
func (s *Store) ReleaseTestCase(ctx context.Context, t ReleaseTest) (api.AgentTest, error) {
	raw, err := s.q.AgentVersionTests(ctx, s.pool, sqlc.AgentVersionTestsParams{AgentID: t.AgentID, AccountID: t.AccountID, Version: int32(t.Version)})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.AgentTest{}, ErrNotFound
	}
	if err != nil {
		return api.AgentTest{}, fmt.Errorf("read test cases: %w", err)
	}
	var cases []api.AgentTest
	if err := json.Unmarshal(raw, &cases); err != nil {
		return api.AgentTest{}, fmt.Errorf("decode test cases: %w", err)
	}
	for _, c := range cases {
		if c.Name == t.Case {
			return c, nil
		}
	}
	return api.AgentTest{}, ErrNotFound
}

// StartReleaseTest admits the case's run and marks the case running, in one
// transaction. The run belongs to the hidden agent of dev runs: it delivers
// nothing, starts from no trigger and has only the tools the case allows.
func (s *Store) StartReleaseTest(ctx context.Context, t ReleaseTest, c api.AgentTest, limits AdmitLimits) error {
	return s.locked(ctx, t.AccountID, func(tx pgx.Tx) error {
		if _, err := s.q.LockPendingAgentTest(ctx, tx, t.ID); errors.Is(err, pgx.ErrNoRows) {
			return nil // another worker started it
		} else if err != nil {
			return fmt.Errorf("lock agent test: %w", err)
		}
		agentID, number, err := s.testVersion(ctx, tx, t.AccountID, t.AgentID, t.Agent, t.Version, c.AllowTools)
		if err != nil {
			return err
		}
		admission := testAdmission(t.AccountID, t.Agent, c, limits)
		run, err := s.admitVersion(ctx, tx, admission, agentID, number, Offer{})
		if err != nil {
			return err
		}
		if err := s.q.StartAgentTest(ctx, tx, sqlc.StartAgentTestParams{RunID: run, ID: t.ID}); err != nil {
			return fmt.Errorf("start agent test: %w", err)
		}
		return nil
	})
}

// testVersion is the version of the hidden agent of dev runs that a test of an
// agent's version runs: nothing it does leaves the test.
func (s *Store) testVersion(ctx context.Context, tx pgx.Tx, accountID, agentID, name string, number int, allowTools []string) (string, int, error) {
	version, err := s.version(ctx, tx, accountID, agentID, number)
	if err != nil {
		return "", 0, err
	}
	spec := version.VersionSpec
	spec.Deliveries, spec.Triggers, spec.Tests, spec.Fanout = nil, nil, nil, nil
	spec.KeepWorkspace = false // nothing can continue a run of the hidden agent
	spec.CapabilityPolicy = agenttests.Policy(spec.CapabilityPolicy, allowTools)
	row, err := s.q.UpsertDevAgent(ctx, tx, sqlc.UpsertDevAgentParams{AccountID: accountID, Name: name})
	if err != nil {
		return "", 0, fmt.Errorf("upsert dev agent: %w", err)
	}
	agent := agentFrom(sqlc.GetActiveAgentRow(row))
	number, err = s.deployedVersion(ctx, tx, accountID, agent, spec)
	return agent.ID, number, err
}

func testAdmission(accountID, agent string, c api.AgentTest, limits AdmitLimits) Admission {
	a := Admission{AccountID: accountID, Agent: agent, Trigger: api.AgentRunTriggerTest, Inputs: c.Inputs, Limits: limits}
	if c.Checkout != nil {
		a.Checkout = &Checkout{Repository: c.Checkout.Repository, Commit: c.Checkout.Commit}
	}
	if g := c.GitHubTarget(); g != nil {
		a.GitHub = &GitHubTarget{Repository: g.Repository, Number: g.Number}
	}
	return a
}

// RunResult is a finished run's result.json; nil when it wrote none.
func (s *Store) RunResult(ctx context.Context, accountID, runID string) (json.RawMessage, error) {
	raw, err := s.q.AgentRunResult(ctx, s.pool, sqlc.AgentRunResultParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read run result: %w", err)
	}
	return raw, nil
}

// RetryReleaseTest returns a case to the queue after delay.
func (s *Store) RetryReleaseTest(ctx context.Context, id, detail string, delay time.Duration) error {
	if err := s.q.RetryAgentTest(ctx, s.pool, sqlc.RetryAgentTestParams{Detail: optText(truncateMessage(detail)),
		DelaySeconds: int32(delay / time.Second), ID: id}); err != nil {
		return fmt.Errorf("retry agent test: %w", err)
	}
	return nil
}

// FinishReleaseTest records how a case ended.
func (s *Store) FinishReleaseTest(ctx context.Context, id, state, detail string) error {
	if err := s.q.FinishAgentTest(ctx, s.pool, sqlc.FinishAgentTestParams{State: state, Detail: optText(truncateMessage(detail)), ID: id}); err != nil {
		return fmt.Errorf("finish agent test: %w", err)
	}
	return nil
}

// WaitReleaseTest looks at a running case again after delay.
func (s *Store) WaitReleaseTest(ctx context.Context, id string, delay time.Duration) error {
	if err := s.q.WaitAgentTest(ctx, s.pool, sqlc.WaitAgentTestParams{DelaySeconds: int32(delay / time.Second), ID: id}); err != nil {
		return fmt.Errorf("wait for agent test: %w", err)
	}
	return nil
}

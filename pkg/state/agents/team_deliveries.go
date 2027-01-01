package agents

// ADR-20261229103500 §7: a team delivers its result once, when its mission
// finishes. The deliveries belong to the run that did the result task, which
// ended before the work was approved, as those of a fan-out's chosen winner do.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// teamBuckets replaces the bucket names of a team's deliveries with their
// IDs, and records the app that owns them.
func (s *Store) teamBuckets(ctx context.Context, tx pgx.Tx, in TeamDeploy, team string, declared []api.AgentTeamDelivery) ([]api.AgentTeamDelivery, error) {
	out := slices.Clone(declared)
	for i := range out {
		if out[i].Type != api.AgentDeliveryBucket {
			continue
		}
		id, err := s.q.AgentBucketNamed(ctx, tx, sqlc.AgentBucketNamedParams{AccountID: in.AccountID, AppID: in.Buckets.AppID, Scope: in.Buckets.Scope, Name: out[i].Bucket})
		if noRows(err) {
			return nil, &ReferenceError{Agent: team, Kind: ReferenceBucket, Name: out[i].Bucket, Team: true}
		}
		if err != nil {
			return nil, fmt.Errorf("find delivery bucket: %w", err)
		}
		out[i].Bucket, out[i].App = id, in.Buckets.AppID
	}
	return out, nil
}

// teamDelivery is what a team delivers and from which run.
type teamDelivery struct {
	declared []Delivery
	// run did the result task; empty when no hosted agent did, or not yet.
	run string
	// redacted is a result that a person took off the task.
	pullRequest, finished, redacted bool
}

func (s *Store) teamDelivery(ctx context.Context, db sqlc.DBTX, mission pgtype.UUID) (teamDelivery, error) {
	r, err := s.q.AgentMissionTeamDelivery(ctx, db, mission)
	if err != nil {
		return teamDelivery{}, fmt.Errorf("read the team's deliveries: %w", err)
	}
	out := teamDelivery{run: r.RunID, pullRequest: r.PullRequest, finished: r.Finished, redacted: r.Redacted}
	if err := json.Unmarshal(r.Deliver, &out.declared); err != nil {
		return out, fmt.Errorf("decode the team's deliveries: %w", err)
	}
	return out, nil
}

func (d teamDelivery) needsMissingPullRequest(x Delivery) bool {
	return !d.pullRequest && api.AgentDeliveryNeedsPullRequest(x.Type)
}

// skips says why a delivery of a finished team is not made; nil when it is.
func (d teamDelivery) skips(x Delivery) *api.AgentRunOutcome {
	switch {
	case d.run == "":
		return &api.AgentRunOutcome{Code: "no_agent_run", Message: "no hosted agent's run did the result task"}
	case d.redacted:
		return &api.AgentRunOutcome{Code: "result_redacted", Message: "the result was redacted before the team finished"}
	case d.needsMissingPullRequest(x):
		return &api.AgentRunOutcome{Code: "no_pull_request", Message: "no pull request started this team"}
	}
	return nil
}

// deliverTeam queues the deliveries of a team that has just finished.
func (s *Store) deliverTeam(ctx context.Context, tx pgx.Tx, mission pgtype.UUID) error {
	d, err := s.teamDelivery(ctx, tx, mission)
	if err != nil || d.run == "" || len(d.declared) == 0 {
		return err
	}
	team, err := s.q.AgentMissionTeam(ctx, tx, mission)
	if err != nil {
		return fmt.Errorf("read the mission's team: %w", err)
	}
	account := team.AccountID.String()
	plan, _, err := s.deliveryPlan(ctx, tx, account, d.run)
	if err != nil {
		return err
	}
	// The comment and check a later mission updates are the team's, whichever
	// agent did the work.
	plan.AgentID = "team:" + team.AppID.String() + ":" + team.Name
	out, err := s.outputs(ctx, tx, account, d.run)
	if err != nil && !errors.Is(err, ErrNotFound) { // kept for a limited time
		return err
	}
	if out.Files, err = s.teamFiles(ctx, tx, d.run); err != nil {
		return err
	}
	// The work was approved, so a late request to stop its run is moot.
	if err := s.q.ClearAgentRunCancel(ctx, tx, d.run); err != nil {
		return fmt.Errorf("clear the cancel request: %w", err)
	}
	for i, x := range d.declared {
		if d.skips(x) != nil {
			continue
		}
		if err := s.q.InsertAgentDelivery(ctx, tx, deliveryRow(account, d.run, i, x, plan, Finish{Result: out.Result, Files: out.Files})); err != nil {
			return fmt.Errorf("insert the team's delivery: %w", err)
		}
	}
	return nil
}

// teamFiles lists the output files of a team's run, with those of the runs it
// went on from that it did not write again. Repository changes are always
// compared with the checkout, so only the run's own count.
func (s *Store) teamFiles(ctx context.Context, tx pgx.Tx, run string) ([]OutputFile, error) {
	rows, err := s.q.AgentTeamRunFiles(ctx, tx, run)
	if err != nil {
		return nil, fmt.Errorf("read the team's output files: %w", err)
	}
	var out []OutputFile
	seen := map[string]bool{}
	for _, raw := range rows {
		var files []OutputFile
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, fmt.Errorf("decode output files: %w", err)
		}
		for _, f := range files {
			if !seen[f.Name] {
				out = append(out, f)
			}
			seen[f.Name] = true
		}
		seen[api.AgentRepositoryChangesFile] = true
	}
	return out, nil
}

// teamDeliveries reports what became of each of a finished team's deliveries.
func (s *Store) teamDeliveries(ctx context.Context, db sqlc.DBTX, team sqlc.AgentMissionTeam) ([]api.AgentRunDelivery, error) {
	d, err := s.teamDelivery(ctx, db, team.MissionID)
	if err != nil || !d.finished || len(d.declared) == 0 {
		return nil, err
	}
	var made []api.AgentRunDelivery
	if d.run != "" {
		if made, err = s.runDeliveries(ctx, db, team.AccountID.String(), d.run); err != nil {
			return nil, err
		}
	}
	out := make([]api.AgentRunDelivery, 0, len(d.declared))
	for _, x := range d.declared {
		// A team declares each type once.
		if i := slices.IndexFunc(made, func(m api.AgentRunDelivery) bool { return m.Type == x.Type }); i >= 0 {
			out = append(out, made[i])
			continue
		}
		why := d.skips(x)
		if why == nil {
			why = &api.AgentRunOutcome{Code: "finished_early", Message: "the mission was finished before the team was done"}
		}
		out = append(out, api.AgentRunDelivery{Type: x.Type, State: api.AgentDeliverySkipped, Outcome: why})
	}
	return out, nil
}

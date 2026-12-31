package agents

// ADR-20261229103500 §4: a schedule, a pull request or a webhook starts a
// released team. schedd calls this from the team's generated workflow.
import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// TeamTrigger is one event of a trigger that starts a team.
type TeamTrigger struct {
	// Workflow is the generated workflow's name, RunID its run, which starts
	// one mission at most. At orders the events of a pull request: when it
	// changed, or for other triggers when that run was made.
	Workflow, RunID string
	At              time.Time
	Overlap         string
	AccountID       string
	OrgID           string
	AppID, App      string
	Team            string
	Inputs          json.RawMessage
	// Untrusted marks inputs an outsider may have written.
	Untrusted bool
	// GitHub is the pull request the team works on, and Commit the one its
	// runs get.
	GitHub *GitHubTarget
	Commit string
}

// Why a trigger started nothing.
const (
	TeamSkippedOpen   = "an earlier mission of this trigger is still open"
	TeamSkippedNewer  = "a later event of this pull request already started the team"
	TeamSkippedAbsent = "the app's live release no longer has this team"
)

// TeamTriggered is what a trigger did: the mission it started, or why it
// started none. Replaced are the missions it cancelled.
type TeamTriggered struct {
	MissionID string   `json:"mission_id,omitempty"`
	Skipped   string   `json:"skipped,omitempty"`
	Replaced  []string `json:"replaced,omitempty"`
}

func (e TeamTrigger) samePullRequest(repository pgtype.Text, number pgtype.Int8) bool {
	return e.GitHub != nil && repository.String == e.GitHub.Repository && number.Int64 == e.GitHub.Number
}

func (e TeamTrigger) record(p *sqlc.InsertAgentMissionTeamParams) {
	p.Trigger, p.WorkflowRunID, p.TriggeredAt, p.Untrusted = optText(e.Workflow), eventID(e.RunID), eventTime(e.At), e.Untrusted
	if e.GitHub != nil {
		p.GithubRepository, p.GithubNumber, p.CheckoutCommit = optText(e.GitHub.Repository), optInt8(e.GitHub.Number), optText(e.Commit)
	}
}

// title names the pull request, so that open missions can be told apart.
func (e TeamTrigger) title() string {
	if e.GitHub == nil {
		return e.Team
	}
	if title := fmt.Sprintf("%s: %s#%d", e.Team, e.GitHub.Repository, e.GitHub.Number); len(title) <= api.AgentMissionTitleMaxBytes {
		return title
	}
	return e.Team
}

// TriggerTeam starts the team, unless its overlap rule says otherwise. The
// same workflow run answers with the mission it already started. The mission
// belongs to the app's account, whose release agreed to it.
func (s *Store) TriggerTeam(ctx context.Context, e TeamTrigger, now time.Time) (TeamTriggered, error) {
	in := TeamStart{Actor: MissionActor{AccountID: e.AccountID, Person: true}, AccountID: e.AccountID, OrgID: e.OrgID, AppID: e.AppID, App: e.App,
		Name: e.Team, Title: e.title(), Inputs: e.Inputs, trigger: &e, Limits: MissionLimits{MaxDepth: api.AgentMissionDefaultDepth,
			MaxThreads: api.AgentMissionDefaultThreads, MaxHandoffs: api.AgentMissionDefaultHandoffs, MaxJobs: api.AgentMissionDefaultJobs}}
	if err := in.check(); err != nil {
		return TeamTriggered{}, err
	}
	var out TeamTriggered
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock keeps two events of one pull request apart.
		if err := s.q.LockAgentHandoffs(ctx, tx, e.AccountID); err != nil {
			return err
		}
		started, err := s.q.AgentMissionTeamByWorkflowRun(ctx, tx, eventID(e.RunID))
		if err == nil {
			out = TeamTriggered{MissionID: started.String()}
			return nil
		}
		if !noRows(err) {
			return fmt.Errorf("read a triggered team: %w", err)
		}
		found, err := s.releasedTeams(ctx, tx, e.AppID, e.Team)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			out = TeamTriggered{Skipped: TeamSkippedAbsent}
			return nil
		}
		if out, err = s.overlap(ctx, tx, e, now); err != nil || out.Skipped != "" {
			return err
		}
		t, err := s.startTeam(ctx, tx, in, now)
		if err != nil {
			return err
		}
		out.MissionID = t.m.ID.String()
		return nil
	})
	if err != nil {
		return TeamTriggered{}, err
	}
	return out, nil
}

// overlap applies the trigger's rule to the team's open missions. A pull
// request's rule looks at the missions of that pull request only.
func (s *Store) overlap(ctx context.Context, tx pgx.Tx, e TeamTrigger, now time.Time) (TeamTriggered, error) {
	var out TeamTriggered
	if e.GitHub != nil && e.Overlap == api.AgentTeamOverlapReplace {
		// Workflow runs can start out of order. The newest commit wins.
		newer, err := s.q.AgentMissionTeamStartedAfter(ctx, tx, sqlc.AgentMissionTeamStartedAfterParams{AppID: eventID(e.AppID), Name: e.Team,
			TriggeredAt: eventTime(e.At), Repository: e.GitHub.Repository, Number: e.GitHub.Number})
		if err != nil {
			return out, fmt.Errorf("read later events: %w", err)
		}
		if newer {
			return TeamTriggered{Skipped: TeamSkippedNewer}, nil
		}
	}
	open, err := s.q.OpenAgentMissionTeams(ctx, tx, sqlc.OpenAgentMissionTeamsParams{AccountID: eventID(e.AccountID), AsOf: eventTime(now), AppID: eventID(e.AppID), Name: e.Team})
	if err != nil {
		return out, fmt.Errorf("read the team's open missions: %w", err)
	}
	left := len(open)
	for _, o := range open {
		same := o.Trigger.String == e.Workflow
		if e.GitHub != nil {
			same = o.Trigger.Valid && e.samePullRequest(o.GithubRepository, o.GithubNumber)
		}
		if !same {
			continue
		}
		switch e.Overlap {
		case api.AgentTeamOverlapSkip:
			return TeamTriggered{Skipped: TeamSkippedOpen}, nil
		case api.AgentTeamOverlapReplace:
			m, err := s.q.LockAgentMission(ctx, tx, o.MissionID)
			if err != nil {
				return out, fmt.Errorf("lock the mission to replace: %w", err)
			}
			if m.State != MissionOpen { // it ended while this waited for the lock
				left--
				continue
			}
			if _, err := s.closeMission(ctx, tx, m, MissionCancelled, now); err != nil {
				return out, fmt.Errorf("replace an open mission: %w", err)
			}
			out.Replaced = append(out.Replaced, o.MissionID.String())
			left--
		}
	}
	if left >= api.AgentTeamMissionsOpenMax {
		return out, &LimitError{Limit: "AgentTeamMissionsOpenMax", Max: api.AgentTeamMissionsOpenMax, Observed: left}
	}
	return out, nil
}

package agents

// ADR-20261229103500: agent teams of an app's gregale.yaml. A deployment pins
// the version of each team, as it does for agents, and starting a team makes
// a mission with its workers and tasks in one transaction.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// TeamMemberError is a team member the account can't run.
type TeamMemberError struct {
	Team, Agent string
	// Missing is an agent the account doesn't have; otherwise it has no
	// version to run.
	Missing bool
}

func (e *TeamMemberError) Error() string {
	if e.Missing {
		return fmt.Sprintf("teams.%s: this account has no hosted agent %q", e.Team, e.Agent)
	}
	return fmt.Sprintf("team %s: agent %q has no released version; deploy the app that manages it", e.Team, e.Agent)
}

// ErrTeamKeyReused is an idempotency key that started the team with other
// inputs.
var ErrTeamKeyReused = errors.New("this idempotency key already started the team with other inputs, title or budget")

func noRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// TeamDeploy is the deployment that declares teams.
type TeamDeploy struct {
	AccountID, AppID string
	// Shared names each team's members that another app, or the API, releases.
	Shared map[string][]string
	// Buckets is the app and scope whose buckets the teams name. A preview
	// uses its production app's, as its agents do.
	Buckets DeployTarget
}

// ResolveTeams returns the version of each declared team for a deployment of
// the app. An unchanged team keeps its version.
func (s *Store) ResolveTeams(ctx context.Context, in TeamDeploy, teams map[string]api.AgentTeamDefinition, now time.Time) (map[string]int, error) {
	accountID, appID := in.AccountID, in.AppID
	pins := make(map[string]int, len(teams))
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		for _, name := range slices.Sorted(maps.Keys(teams)) {
			for _, agent := range in.Shared[name] {
				if _, err := s.activeAgent(ctx, tx, accountID, agent); errors.Is(err, ErrNotFound) {
					return &TeamMemberError{Team: name, Agent: agent, Missing: true}
				} else if err != nil {
					return err
				}
			}
			def := teams[name]
			var err error
			if def.Triggers, err = s.endpointTriggers(ctx, tx, accountID, appID, name, true, def.Triggers); err != nil {
				return err
			}
			if def.Deliver, err = s.teamBuckets(ctx, tx, in, name, def.Deliver); err != nil {
				return err
			}
			raw, err := json.Marshal(def)
			if err != nil {
				return fmt.Errorf("encode team %s: %w", name, err)
			}
			sum := sha256.Sum256(append([]byte("gregale-agent-team-v1\n"), raw...))
			digest := hex.EncodeToString(sum[:])
			version, err := s.q.AgentTeamVersionByDigest(ctx, tx, sqlc.AgentTeamVersionByDigestParams{AppID: eventID(appID), Name: name, Digest: digest})
			if noRows(err) {
				version, err = s.q.InsertAgentTeamVersion(ctx, tx, sqlc.InsertAgentTeamVersionParams{AppID: eventID(appID), Name: name, Digest: digest,
					Definition: raw, CreatedAt: eventTime(now)})
			}
			if err != nil {
				return fmt.Errorf("version of team %s: %w", name, err)
			}
			pins[name] = int(version)
		}
		return nil
	})
	return pins, err
}

type releasedTeam struct {
	api.AgentTeam
	agents map[string]int
}

func (s *Store) releasedTeams(ctx context.Context, db sqlc.DBTX, appID, name string) ([]releasedTeam, error) {
	rows, err := s.q.ReleasedAgentTeams(ctx, db, sqlc.ReleasedAgentTeamsParams{AppID: eventID(appID), Name: name})
	if err != nil {
		return nil, fmt.Errorf("read released teams: %w", err)
	}
	out := make([]releasedTeam, 0, len(rows))
	for _, r := range rows {
		t := releasedTeam{AgentTeam: api.AgentTeam{Name: r.Name, Version: int(r.Version)}}
		if err := json.Unmarshal(r.Definition, &t.Definition); err != nil {
			return nil, fmt.Errorf("decode team %s: %w", r.Name, err)
		}
		if err := json.Unmarshal(r.Agents, &t.agents); err != nil {
			return nil, fmt.Errorf("decode the release's agents: %w", err)
		}
		out = append(out, t)
	}
	return out, nil
}

// ReleasedTeams lists the teams of the app's live release.
func (s *Store) ReleasedTeams(ctx context.Context, appID string) ([]api.AgentTeam, error) {
	rows, err := s.releasedTeams(ctx, s.pool, appID, "")
	out := make([]api.AgentTeam, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.AgentTeam)
	}
	return out, err
}

// TeamStart starts a released team.
type TeamStart struct {
	Actor MissionActor
	// AccountID owns the app, so the mission and its agents too.
	AccountID        string
	OrgID            string
	AppID, App, Name string
	// Title defaults to the team's name. BudgetCents can only lower the
	// team's own budget; 0 keeps it.
	Title          string
	BudgetCents    int64
	Inputs         json.RawMessage
	IdempotencyKey string
	Limits         MissionLimits
	// trigger is what started the team, if not a person or program.
	trigger *TeamTrigger
}

// check normalizes the inputs, which must be a JSON object or nothing.
func (in *TeamStart) check() error {
	limit := api.AgentTeamInputsMaxBytes
	if in.trigger != nil { // a webhook's inputs hold its whole event, as an agent's do
		limit = api.AgentRunInputsMaxBytes
	}
	if in.Inputs = omitNull(in.Inputs); in.Inputs != nil {
		if len(in.Inputs) > limit || !strings.HasPrefix(strings.TrimSpace(string(in.Inputs)), "{") || !json.Valid(in.Inputs) ||
			!plainText(string(in.Inputs)) || strings.Contains(string(in.Inputs), `\u0000`) {
			return fmt.Errorf("%w: inputs must be a JSON object of at most %d bytes", ErrMissionInput, limit)
		}
	}
	return nil
}

// StartTeam makes the team's mission. The same idempotency key answers the
// mission it made, with existing set.
func (s *Store) StartTeam(ctx context.Context, in TeamStart, now time.Time) (out MissionView, team *api.AgentMissionTeam, existing bool, err error) {
	if err := in.check(); err != nil {
		return out, nil, false, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The lock keeps two starts under one key apart.
		if err := s.q.LockAgentHandoffs(ctx, tx, in.AccountID); err != nil {
			return err
		}
		if in.IdempotencyKey != "" {
			m, err := s.startedTeam(ctx, tx, in)
			if err != nil {
				return err
			}
			if m != nil {
				existing = true
				if out, err = s.missionView(ctx, tx, *m, sqlc.AgentMissionThread{}, now); err != nil {
					return err
				}
				team, err = s.teamOf(ctx, tx, m.ID)
				return err
			}
		}
		t, err := s.startTeam(ctx, tx, in, now)
		if err != nil {
			return err
		}
		if out, err = s.missionView(ctx, tx, t.m, sqlc.AgentMissionThread{}, now); err != nil {
			return err
		}
		team, err = s.teamOf(ctx, tx, t.m.ID)
		return err
	})
	return out, team, existing, err
}

// startedTeam is the mission this key already started; nil without one.
func (s *Store) startedTeam(ctx context.Context, tx pgx.Tx, in TeamStart) (*sqlc.AgentMission, error) {
	r, err := s.q.AgentMissionTeamByKey(ctx, tx, sqlc.AgentMissionTeamByKeyParams{AppID: eventID(in.AppID), Name: in.Name, IdempotencyKey: in.IdempotencyKey})
	if noRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read a started team: %w", err)
	}
	m, err := s.q.AgentMission(ctx, tx, r.MissionID)
	if err != nil {
		return nil, err
	}
	// Someone who may not read that mission must not learn of it.
	if _, err := s.access(ctx, tx, m, in.Actor); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrTeamKeyReused
		}
		return nil, err
	}
	if !sameJSON(r.Inputs, in.Inputs) || in.Title != "" && in.Title != m.Title || in.BudgetCents != 0 && in.BudgetCents > m.BudgetCents {
		return nil, ErrTeamKeyReused
	}
	return &m, nil
}

func (s *Store) startTeam(ctx context.Context, tx pgx.Tx, in TeamStart, now time.Time) (*missionTx, error) {
	found, err := s.releasedTeams(ctx, tx, in.AppID, in.Name)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 || in.Name == "" {
		return nil, ErrNotFound
	}
	team, def := found[0], found[0].Definition
	if in.BudgetCents < 0 || in.BudgetCents > def.BudgetCents {
		return nil, fmt.Errorf("%w: budget_cents can only lower the team's own budget of %d", ErrMissionInput, def.BudgetCents)
	}
	invited, err := s.teamInvites(ctx, tx, in, def, now)
	if err != nil {
		return nil, err
	}
	actor := in.Actor
	versions, reserved := map[string]int{}, make([]string, 0, len(def.Members))
	for _, m := range def.Members {
		if m.Outside {
			if k := invited[m.Agent].KeyPrincipal; k.Valid && !actor.Person && k == eventID(actor.KeyPrincipal) {
				actor.KeyName = m.Agent // the key that starts the team has this role
			} else {
				reserved = append(reserved, m.Agent)
			}
			continue
		}
		if versions[m.Agent], err = s.memberVersion(ctx, tx, in.AccountID, team, m); err != nil {
			return nil, err
		}
		reserved = append(reserved, m.Agent)
	}
	start := RootlessMissionStart{Actor: actor, AccountID: in.AccountID, OrgID: in.OrgID, Title: in.Title, Limits: in.Limits, BudgetCents: in.BudgetCents,
		Lifetime: time.Duration(def.DeadlineSeconds) * time.Second}
	if start.Title == "" {
		start.Title = in.Name
	}
	if start.BudgetCents == 0 {
		start.BudgetCents = def.BudgetCents
	}
	if start.Lifetime == 0 {
		start.Lifetime = api.AgentMissionDefaultSeconds * time.Second
	}
	t, err := s.startRootless(ctx, tx, start, reserved, now)
	if err != nil {
		return nil, err
	}
	for _, m := range def.Members {
		if m.Outside {
			err = t.addInvited(ctx, invited[m.Agent])
		} else {
			err = t.addTeamWorker(ctx, m, versions[m.Agent])
		}
		if err != nil {
			return nil, err
		}
	}
	result, err := t.createTeamTasks(ctx, def)
	if err != nil {
		return nil, fmt.Errorf("tasks of team %s: %w", in.Name, err)
	}
	row := sqlc.InsertAgentMissionTeamParams{MissionID: t.m.ID, AccountID: t.m.AccountID, AppID: eventID(in.AppID),
		App: in.App, Name: in.Name, Version: int32(team.Version), ResultTask: result, Inputs: in.Inputs, IdempotencyKey: optText(in.IdempotencyKey), CreatedAt: eventTime(now)}
	if in.trigger != nil {
		in.trigger.record(&row)
	}
	return t, s.q.InsertAgentMissionTeam(ctx, tx, row)
}

// memberVersion fixes the version a member runs for the whole mission: the
// one the team's release pins, or for a shared agent the one released now.
func (s *Store) memberVersion(ctx context.Context, tx pgx.Tx, accountID string, team releasedTeam, m api.AgentTeamMember) (int, error) {
	missing := &TeamMemberError{Team: team.Name, Agent: m.Agent}
	agent, err := s.activeAgent(ctx, tx, accountID, m.Agent)
	if errors.Is(err, ErrNotFound) {
		return 0, missing
	}
	if err != nil {
		return 0, err
	}
	version := team.agents[m.Agent]
	switch {
	case !m.Shared:
	case agent.AppID == "":
		version = agent.LatestVersion
	default:
		// A deleted app keeps its deployments until it is purged.
		app, err := s.managingApp(ctx, tx, accountID, agent)
		if err != nil {
			return 0, err
		}
		if app == "" {
			return 0, missing
		}
		if version, err = s.releasedVersion(ctx, tx, agent); errors.Is(err, ErrNotReleased) {
			return 0, missing
		}
		if err != nil {
			return 0, err
		}
	}
	if version == 0 {
		return 0, missing
	}
	return version, nil
}

func (t *missionTx) addTeamWorker(ctx context.Context, m api.AgentTeamMember, version int) error {
	p, err := t.workerParticipant(ctx, MissionWorkerAdd{Agent: m.Agent})
	if err != nil {
		return err
	}
	return t.s.q.UpsertAgentMissionWorker(ctx, t.tx, sqlc.UpsertAgentMissionWorkerParams{ParticipantID: p.ID, MissionID: t.m.ID, AccountID: t.m.AccountID,
		Agent: m.Agent, Labels: []string{}, MaxRuns: int32(m.MaxRuns), At: eventTime(t.now), AgentVersion: int32(version), AssignedOnly: true})
}

// createTeamTasks creates the team's tasks and answers the number of the one
// whose result is the team's.
func (t *missionTx) createTeamTasks(ctx context.Context, def api.AgentTeamDefinition) (int32, error) {
	first := t.m.Tasks + 1
	number := func(key string) int32 {
		return first + int32(slices.IndexFunc(def.Tasks, func(d api.AgentTeamTask) bool { return d.Key == key }))
	}
	in, extra := make([]MissionTaskInput, len(def.Tasks)), make([]teamTask, len(def.Tasks))
	for i, d := range def.Tasks {
		in[i] = MissionTaskInput{Key: d.Key, Title: d.Title, Brief: d.Brief, Assignee: d.Agent, ResultSchema: d.ResultSchema, OutputFiles: d.OutputFiles}
		extra[i] = teamTask{plan: d.Plan, approve: d.Approve, maxRounds: d.Rounds}
		for _, need := range d.Needs {
			if key, planned := strings.CutSuffix(need, ".tasks"); planned {
				extra[i].needsPlans = append(extra[i].needsPlans, number(key))
			} else {
				in[i].Needs = append(in[i].Needs, need)
			}
		}
		if d.Reviews != "" {
			extra[i].reviews = number(d.Reviews)
			if !slices.Contains(in[i].Needs, d.Reviews) {
				in[i].Needs = append(in[i].Needs, d.Reviews)
			}
		}
	}
	keys, err := planKeys(in)
	if err != nil {
		return 0, err
	}
	for i := range in {
		if _, err := t.create(ctx, in[i], first, keys, extra[i]); err != nil {
			return 0, err
		}
	}
	t.m.Tasks += int32(len(in))
	return number(def.Result), nil
}

// MissionTeam is the team that started a mission; nil for any other mission.
// The caller has checked that the mission may be read.
func (s *Store) MissionTeam(ctx context.Context, id string) (*api.AgentMissionTeam, error) {
	return s.teamOf(ctx, s.pool, eventID(id))
}

// Why a team waits for a person.
const (
	TeamNoticeQuestion = "question"
	TeamNoticeStopped  = "stopped"
	TeamNoticeStuck    = "stuck"
	// TeamNoticeWaiting is a task for an agent that runs elsewhere.
	TeamNoticeWaiting = "waiting"
)

// MissionTeamNotice is a team's mission that can't go on without a person.
type MissionTeamNotice struct {
	MissionID, AccountID, OrgID, Title, Team, TaskTitle, Reason, ReviewURL string
	Seq                                                                    int64
	Task, Attempts                                                         int
	Waiting, ChannelsNotified                                              bool
}

// QueueMissionTeamNotices adds a notice for each new cause a team waits for.
// pageBase is the mission page URL that the mission ID completes.
func (s *Store) QueueMissionTeamNotices(ctx context.Context, pageBase string, now time.Time) error {
	return s.q.QueueAgentMissionTeamNotices(ctx, s.pool, sqlc.QueueAgentMissionTeamNoticesParams{PageBase: pageBase, AsOf: eventTime(now),
		WaitingSince: eventTime(now.Add(-api.AgentTeamOutsideWaitSeconds * time.Second))})
}

// ClaimMissionTeamNotices leases up to limit due notices.
func (s *Store) ClaimMissionTeamNotices(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]MissionTeamNotice, error) {
	rows, err := s.q.ClaimAgentMissionTeamNotices(ctx, s.pool, sqlc.ClaimAgentMissionTeamNoticesParams{AsOf: eventTime(now), MaxRows: int32(limit), LeaseUntil: eventTime(now.Add(lease))})
	if err != nil {
		return nil, err
	}
	out := make([]MissionTeamNotice, 0, len(rows))
	for _, r := range rows {
		n := MissionTeamNotice{MissionID: r.MissionID.String(), AccountID: r.AccountID.String(), Title: r.Title, Team: r.Team, TaskTitle: r.TaskTitle,
			Reason: r.Reason, ReviewURL: r.ReviewUrl, Seq: r.Seq, Task: int(r.Number), Attempts: int(r.Attempts), Waiting: r.Waiting, ChannelsNotified: r.ChannelsNotified}
		if r.OrgID.Valid {
			n.OrgID = r.OrgID.String()
		}
		out = append(out, n)
	}
	return out, nil
}

// MarkMissionTeamNoticeChannels records that the bound channels got it.
func (s *Store) MarkMissionTeamNoticeChannels(ctx context.Context, n MissionTeamNotice, now time.Time) error {
	return s.q.MarkAgentMissionTeamNoticeChannels(ctx, s.pool, sqlc.MarkAgentMissionTeamNoticeChannelsParams{At: eventTime(now), MissionID: eventID(n.MissionID), Seq: n.Seq})
}

// FinishMissionTeamNotice records a notice's outcome.
func (s *Store) FinishMissionTeamNotice(ctx context.Context, n MissionTeamNotice, state, lastError string, now time.Time) error {
	return s.q.FinishAgentMissionTeamNotice(ctx, s.pool, sqlc.FinishAgentMissionTeamNoticeParams{State: state, At: eventTime(now), LastError: optText(lastError),
		MissionID: eventID(n.MissionID), Seq: n.Seq})
}

// RetryMissionTeamNotice tries a notice again at next; after maxAttempts it
// fails.
func (s *Store) RetryMissionTeamNotice(ctx context.Context, n MissionTeamNotice, cause string, next time.Time, maxAttempts int) error {
	if r := []rune(strings.ToValidUTF8(cause, "")); len(r) > 256 {
		cause = string(r[:256])
	}
	return s.q.RetryAgentMissionTeamNotice(ctx, s.pool, sqlc.RetryAgentMissionTeamNoticeParams{AvailableAt: eventTime(next), LastError: optText(cause),
		MaxAttempts: int32(maxAttempts), MissionID: eventID(n.MissionID), Seq: n.Seq})
}

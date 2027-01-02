package agents

// ADR-20261229103500 §2: an outside role of a team is for an agent that runs
// elsewhere. A person invites one for it, and every later mission of the team
// starts with that agent. A deploy never does, so a pushed file gives no key
// access to anything.
import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrTeamRoleOpen is a role nobody was invited for.
var ErrTeamRoleOpen = errors.New("nobody is invited for this role of the team")

// TeamRoleError is an outside role that keeps a team from starting. Lost is
// an invitation whose key or person may no longer take part.
type TeamRoleError struct {
	App, Team, Role string
	Lost            bool
}

func (e *TeamRoleError) Error() string {
	why := "nobody is invited for the outside role"
	if e.Lost {
		why = "the key was revoked, or its account lost access, for the outside role"
	}
	return fmt.Sprintf("team %s: %s %q; run: gregale agent team invite %s --app %s --role %s --key KEY-ID", e.Team, why, e.Role, e.Team, e.App, e.Role)
}

// TeamRole is one outside role of an app's team.
type TeamRole struct {
	// Actor fills or opens the role. Only a person can.
	Actor MissionActor
	// AccountID owns the app, which belongs to OrgID.
	AccountID, OrgID string
	AppID, App, Team string
	Role             string
	// KeyID is the API key to invite; without one it is the actor's own login.
	KeyID string
}

func teamRole(role string, r *sqlc.AgentTeamInvitesRow) api.AgentTeamRole {
	out := api.AgentTeamRole{Role: role}
	if r == nil {
		return out
	}
	at := r.CreatedAt.Time.UTC()
	out.Kind, out.Name, out.InvitedAt, out.Usable = ParticipantKey, r.KeyLabel, &at, r.Usable
	if !r.KeyPrincipal.Valid {
		out.Kind = ParticipantProfile
		out.Name, _, _ = strings.Cut(r.Email, "@")
	}
	return out
}

func (s *Store) invitesOf(ctx context.Context, db sqlc.DBTX, in TeamRole, now time.Time) ([]sqlc.AgentTeamInvitesRow, error) {
	rows, err := s.q.AgentTeamInvites(ctx, db, sqlc.AgentTeamInvitesParams{OwnerID: eventID(in.AccountID), OrgID: eventID(in.OrgID), AsOf: eventTime(now),
		AppID: eventID(in.AppID), Team: in.Team})
	if err != nil {
		return nil, fmt.Errorf("read the team's invitations: %w", err)
	}
	return rows, nil
}

// outsideRoles are the roles of the app's released team.
func (s *Store) outsideRoles(ctx context.Context, db sqlc.DBTX, in TeamRole) ([]string, error) {
	found, err := s.releasedTeams(ctx, db, in.AppID, in.Team)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 || in.Team == "" {
		return nil, ErrNotFound
	}
	var out []string
	for _, m := range found[0].Definition.Members {
		if m.Outside {
			out = append(out, m.Agent)
		}
	}
	return out, nil
}

// TeamRoles lists the released team's outside roles, then the invitations for
// roles it no longer has.
func (s *Store) TeamRoles(ctx context.Context, in TeamRole, now time.Time) ([]api.AgentTeamRole, error) {
	roles, err := s.outsideRoles(ctx, s.pool, in)
	if err != nil {
		return nil, err
	}
	rows, err := s.invitesOf(ctx, s.pool, in, now)
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentTeamRole, 0, len(roles))
	for _, role := range roles {
		var found *sqlc.AgentTeamInvitesRow
		if i := slices.IndexFunc(rows, func(r sqlc.AgentTeamInvitesRow) bool { return r.Role == role }); i >= 0 {
			found = &rows[i]
		}
		out = append(out, teamRole(role, found))
	}
	for i := range rows {
		if !slices.Contains(roles, rows[i].Role) {
			r := teamRole(rows[i].Role, &rows[i])
			r.Undeclared = true
			out = append(out, r)
		}
	}
	return out, nil
}

// FillTeamRole invites an agent for a role, in place of an earlier one.
// Missions that are open keep the agent they started with.
func (s *Store) FillTeamRole(ctx context.Context, in TeamRole, now time.Time) (out api.AgentTeamRole, err error) {
	if !in.Actor.Person {
		return out, ErrMissionPeopleOnly
	}
	err = s.locked(ctx, in.AccountID, func(tx pgx.Tx) error {
		roles, err := s.outsideRoles(ctx, tx, in)
		if err != nil {
			return err
		}
		if !slices.Contains(roles, in.Role) {
			return fmt.Errorf("%w: role: the released team has no outside role %q", ErrMissionInput, in.Role)
		}
		p := sqlc.PutAgentTeamInviteParams{AppID: eventID(in.AppID), Team: in.Team, Role: in.Role, AccountID: eventID(in.Actor.AccountID),
			InvitedBy: eventID(in.Actor.AccountID), CreatedAt: eventTime(now)}
		if in.KeyID != "" {
			k, err := s.q.AgentMissionInviteKey(ctx, tx, sqlc.AgentMissionInviteKeyParams{ID: eventID(in.KeyID), AsOf: eventTime(now), AccountID: p.AccountID, OrgID: eventID(in.OrgID)})
			if noRows(err) {
				return fmt.Errorf("%w: key_id: no usable key with this ID in your account or the app's organization", ErrMissionInput)
			}
			if err != nil {
				return fmt.Errorf("read the key: %w", err)
			}
			p.AccountID, p.KeyPrincipal = k.AccountID, k.RunsPrincipalID
		}
		rows, err := s.invitesOf(ctx, tx, in, now)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if p.KeyPrincipal.Valid && r.KeyPrincipal == p.KeyPrincipal && r.Role != in.Role {
				return fmt.Errorf("%w: key_id: this key already has the role %q; one agent has one role", ErrMissionInput, r.Role)
			}
		}
		if err := s.q.PutAgentTeamInvite(ctx, tx, p); err != nil {
			return fmt.Errorf("invite for the role: %w", err)
		}
		if rows, err = s.invitesOf(ctx, tx, in, now); err != nil {
			return err
		}
		for i := range rows {
			if rows[i].Role == in.Role {
				out = teamRole(in.Role, &rows[i])
			}
		}
		if !out.Usable { // such as a login that may not work on the team's missions
			return fmt.Errorf("%w: this key or login may not work on the app's missions", ErrMissionInput)
		}
		return nil
	})
	return out, err
}

// OpenTeamRole takes back the invitation for a role. The team doesn't start
// until someone else is invited.
func (s *Store) OpenTeamRole(ctx context.Context, in TeamRole) error {
	if !in.Actor.Person {
		return ErrMissionPeopleOnly
	}
	n, err := s.q.DeleteAgentTeamInvite(ctx, s.pool, sqlc.DeleteAgentTeamInviteParams{AppID: eventID(in.AppID), Team: in.Team, Role: in.Role})
	if err != nil {
		return fmt.Errorf("take back an invitation: %w", err)
	}
	if n == 0 {
		return ErrTeamRoleOpen
	}
	return nil
}

// teamInvites answers who fills each outside role of a team that starts. An
// open role refuses the start.
func (s *Store) teamInvites(ctx context.Context, tx pgx.Tx, in TeamStart, def api.AgentTeamDefinition, now time.Time) (map[string]sqlc.AgentTeamInvitesRow, error) {
	if !slices.ContainsFunc(def.Members, func(m api.AgentTeamMember) bool { return m.Outside }) {
		return nil, nil
	}
	rows, err := s.invitesOf(ctx, tx, TeamRole{AccountID: in.AccountID, OrgID: in.OrgID, AppID: in.AppID, Team: in.Name}, now)
	if err != nil {
		return nil, err
	}
	out := make(map[string]sqlc.AgentTeamInvitesRow, len(rows))
	for _, r := range rows {
		out[r.Role] = r
	}
	for _, m := range def.Members {
		if r, ok := out[m.Agent]; m.Outside && !r.Usable {
			return nil, &TeamRoleError{App: in.App, Team: in.Name, Role: m.Agent, Lost: ok}
		}
	}
	return out, nil
}

// addInvited lets the agent of an outside role take part under its name. The
// key that started the mission already does.
func (t *missionTx) addInvited(ctx context.Context, r sqlc.AgentTeamInvitesRow) error {
	if t.acc.self.Name == r.Role {
		return nil
	}
	p := sqlc.InsertAgentMissionParticipantParams{Name: r.Role, Kind: ParticipantProfile, AccountID: r.AccountID, KeyPrincipal: r.KeyPrincipal, AddedBy: t.acc.self.Name}
	if r.KeyPrincipal.Valid {
		p.Kind = ParticipantKey
	}
	_, err := t.add(ctx, p)
	return err
}

// MissionTeams names the team that started each listed mission.
func (s *Store) MissionTeams(ctx context.Context, missions []string) (map[string]*api.AgentMissionTeam, error) {
	p := make([]pgtype.UUID, len(missions))
	for i, id := range missions {
		p[i] = eventID(id)
	}
	rows, err := s.q.AgentMissionTeamsOf(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("read the missions' teams: %w", err)
	}
	out := make(map[string]*api.AgentMissionTeam, len(rows))
	for _, r := range rows {
		out[r.MissionID.String()] = &api.AgentMissionTeam{App: r.App, Name: r.Name, Version: int(r.Version), ResultTask: int(r.ResultTask),
			Trigger: api.AgentTeamTriggerKind(r.Trigger.String)}
	}
	return out, nil
}

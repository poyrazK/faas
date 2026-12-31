package agents

// ADR-20261225073835 slice 1. A mission can start from an API call instead
// of a hosted thread, and people and agents take part in it by name. People
// in the mission's organization read it; an agent takes part only after a
// person added it.
import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Kinds of mission participants. An app takes part through its hosted
// threads.
const (
	ParticipantPerson  = "person"
	ParticipantProfile = "profile"
	ParticipantKey     = "key"
	ParticipantApp     = "app"
)

var (
	// ErrMissionReadOnly refuses a write from someone who may only read.
	ErrMissionReadOnly = errors.New("you may read this mission but not work on it")
	// ErrMissionManage refuses a control only the starter or an
	// organization owner or admin has.
	ErrMissionManage = errors.New("only the person or key that started the mission, or an organization owner or admin, can do this")
	// ErrMissionPeopleOnly refuses an agent a control kept for people.
	ErrMissionPeopleOnly = errors.New("only a person can do this")
	// ErrMissionProfile refuses a profile its person has not joined under.
	ErrMissionProfile = errors.New("no such profile: join the mission under this name first")
	// ErrMissionInput wraps what is wrong with a request's values.
	ErrMissionInput = errors.New("invalid")
	// ErrParticipantTaken refuses a second participant of the same name or
	// identity.
	ErrParticipantTaken = errors.New("the mission already has this participant")

	participantName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	notNameRun      = regexp.MustCompile(`[^a-z0-9._-]+`)
)

// MissionActor is who asks: a signed-in person, an API key, or a hosted
// app's thread.
type MissionActor struct {
	AccountID string
	Person    bool
	// Profile is the named agent a person's own login acts as.
	Profile string
	// KeyPrincipal is the key's identity across rotation. AgentKey marks an
	// agent's key, which sees only missions it was added to; any other key
	// also reads its own account's missions.
	KeyPrincipal, KeyName string
	AgentKey              bool
	// AppID acts as a hosted app, from the thread that calls.
	AppID, EndpointID, ThreadID string
}

// MissionParticipant is someone who works on a mission.
type MissionParticipant = api.AgentMissionParticipant

type missionAccess struct {
	read, write, manage bool
	parts               []sqlc.AgentMissionParticipant
	self                *sqlc.AgentMissionParticipant
}

func (a *missionAccess) find(match func(sqlc.AgentMissionParticipant) bool) *sqlc.AgentMissionParticipant {
	if i := slices.IndexFunc(a.parts, match); i >= 0 {
		return &a.parts[i]
	}
	return nil
}

func (a *missionAccess) name(id pgtype.UUID) string {
	if p := a.find(func(p sqlc.AgentMissionParticipant) bool { return id.Valid && p.ID == id }); p != nil {
		return p.Name
	}
	return ""
}

// access works out what the actor may do. Someone who may not even read
// gets ErrNotFound, so a mission never shows that it exists.
func (s *Store) access(ctx context.Context, db sqlc.DBTX, m sqlc.AgentMission, a MissionActor) (missionAccess, error) {
	parts, err := s.q.AgentMissionParticipants(ctx, db, m.ID)
	if err != nil {
		return missionAccess{}, err
	}
	out, account := missionAccess{parts: parts}, eventID(a.AccountID)
	own := account.Valid && m.AccountID == account
	switch {
	case a.AppID != "":
		if err := s.appAccess(ctx, db, m, a, &out); err != nil {
			return out, err
		}
	case a.Person:
		if err := s.personAccess(ctx, db, m, a, own, account, &out); err != nil {
			return out, err
		}
	default:
		key := eventID(a.KeyPrincipal)
		out.self = out.find(func(p sqlc.AgentMissionParticipant) bool {
			return key.Valid && p.Kind == ParticipantKey && p.KeyPrincipal == key
		})
		if out.self != nil && out.self.AccountID != m.AccountID {
			belongs, err := s.q.AgentMissionKeyBelongs(ctx, db, sqlc.AgentMissionKeyBelongsParams{KeyPrincipal: key, OrgID: m.OrgID, AccountID: out.self.AccountID})
			if err != nil {
				return out, err
			}
			if !belongs {
				out.self = nil
			}
		}
		out.write = out.self != nil
		out.read = out.write || own && !a.AgentKey
		// An account's ordinary key could always cancel its missions.
		out.manage = out.write && m.StartedKey == key || own && !a.AgentKey
	}
	if !out.read {
		return out, ErrNotFound
	}
	return out, nil
}

func (s *Store) personAccess(ctx context.Context, db sqlc.DBTX, m sqlc.AgentMission, a MissionActor, own bool, account pgtype.UUID, out *missionAccess) error {
	out.read, out.write, out.manage = own, own, own
	if !own && m.OrgID.Valid {
		role, err := s.q.AgentMissionMemberRole(ctx, db, sqlc.AgentMissionMemberRoleParams{OrgID: m.OrgID, AccountID: account})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out.read = err == nil
		out.write = role == "owner" || role == "admin" || role == "developer"
		out.manage = role == "owner" || role == "admin" || out.write && !m.StartedKey.Valid && m.StartedBy == account
	}
	if !out.read {
		return ErrNotFound
	}
	kind := ParticipantPerson
	if a.Profile != "" {
		kind = ParticipantProfile
	}
	out.self = out.find(func(p sqlc.AgentMissionParticipant) bool {
		return p.Kind == kind && p.AccountID == account && (a.Profile == "" || p.Name == a.Profile)
	})
	if a.Profile != "" && out.self == nil {
		return ErrMissionProfile
	}
	return nil
}

// missionTx is one write to a mission under its row lock.
type missionTx struct {
	s   *Store
	tx  pgx.Tx
	m   sqlc.AgentMission
	a   MissionActor
	acc missionAccess
	now time.Time
	// reserved names go to no one freeName names.
	reserved []string
}

// lockedMission runs fn under the mission's row lock with the actor's
// access. The mission may have ended.
func (s *Store) lockedMission(ctx context.Context, id string, a MissionActor, now time.Time, fn func(*missionTx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		m, err := s.q.LockAgentMission(ctx, tx, eventID(id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		acc, err := s.access(ctx, tx, m, a)
		if err != nil {
			return err
		}
		return fn(&missionTx{s: s, tx: tx, m: m, a: a, acc: acc, now: now})
	})
}

// workOn runs fn as a participant of an open mission. A person takes part
// from their first write.
func (s *Store) workOn(ctx context.Context, id string, a MissionActor, now time.Time, fn func(*missionTx) error) error {
	return s.lockedMission(ctx, id, a, now, func(t *missionTx) error {
		if !t.acc.write {
			return ErrMissionReadOnly
		}
		if missionRow(t.m, now).State != MissionOpen {
			return ErrMissionClosed
		}
		if t.acc.self == nil {
			if err := t.join(ctx); err != nil {
				return err
			}
		}
		if err := t.endStaleClaims(ctx); err != nil {
			return err
		}
		return fn(t)
	})
}

// join makes the actor a participant on its first write.
func (t *missionTx) join(ctx context.Context) error {
	if t.a.AppID != "" {
		return t.joinApp(ctx)
	}
	if !t.a.Person {
		return ErrMissionReadOnly
	}
	email, err := t.s.q.AgentMissionAccountEmail(ctx, t.tx, eventID(t.a.AccountID))
	if err != nil {
		return err
	}
	local, _, _ := strings.Cut(email, "@")
	p, err := t.add(ctx, sqlc.InsertAgentMissionParticipantParams{Name: t.freeName(local), Kind: ParticipantPerson, AccountID: eventID(t.a.AccountID)})
	if err != nil {
		return err
	}
	t.acc.self = &p
	return nil
}

// freeName turns text into a participant name no one in the mission has.
func (t *missionTx) freeName(text string) string {
	base := strings.TrimLeft(notNameRun.ReplaceAllString(strings.ToLower(text), "-"), "._-")
	if len(base) > 60 {
		base = base[:60]
	}
	if base = strings.TrimRight(base, "-"); base == "" {
		base = "member"
	}
	name := base
	for i := 2; t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Name == name }) != nil || slices.Contains(t.reserved, name); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

func (t *missionTx) add(ctx context.Context, p sqlc.InsertAgentMissionParticipantParams) (sqlc.AgentMissionParticipant, error) {
	if len(t.acc.parts) >= api.AgentMissionParticipantsMax {
		return sqlc.AgentMissionParticipant{}, &LimitError{Limit: "AgentMissionParticipantsMax", Max: api.AgentMissionParticipantsMax, Observed: len(t.acc.parts) + 1}
	}
	same := t.acc.find(func(o sqlc.AgentMissionParticipant) bool {
		return o.Name == p.Name || p.KeyPrincipal.Valid && o.KeyPrincipal == p.KeyPrincipal || p.AppID.Valid && o.AppID == p.AppID
	})
	if same != nil {
		return sqlc.AgentMissionParticipant{}, fmt.Errorf("%w: %s", ErrParticipantTaken, same.Name)
	}
	p.MissionID, p.JoinedAt = t.m.ID, eventTime(t.now)
	r, err := t.s.q.InsertAgentMissionParticipant(ctx, t.tx, p)
	if err == nil {
		t.acc.parts = append(t.acc.parts, r)
	}
	return r, err
}

// RootlessMissionStart starts a mission from an API call.
type RootlessMissionStart struct {
	Actor MissionActor
	// AccountID owns and pays for the mission; empty is the actor's.
	AccountID string
	// OrgID is the organization whose people may read the mission.
	OrgID       string
	Title       string
	Limits      MissionLimits
	Lifetime    time.Duration
	BudgetCents int64
}

// StartRootlessMission starts a mission no hosted thread is the root of.
// Whoever starts it takes part in it.
func (s *Store) StartRootlessMission(ctx context.Context, in RootlessMissionStart, now time.Time) (MissionView, error) {
	var out MissionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.startRootless(ctx, tx, in, nil, now)
		if err != nil {
			return err
		}
		out, err = s.missionView(ctx, tx, t.m, sqlc.AgentMissionThread{}, now)
		return err
	})
	return out, err
}

// startRootless inserts the mission with its starter, who takes no reserved
// name, and returns a write to it as the starter.
func (s *Store) startRootless(ctx context.Context, tx pgx.Tx, in RootlessMissionStart, reserved []string, now time.Time) (*missionTx, error) {
	a, owner := in.Actor, in.AccountID
	if owner == "" {
		owner = a.AccountID
	}
	if err := s.q.LockAgentHandoffs(ctx, tx, owner); err != nil {
		return nil, err
	}
	open, err := s.q.CountOpenAgentMissions(ctx, tx, eventID(owner))
	if err != nil {
		return nil, err
	}
	if open >= api.AgentMissionsOpenPerAccount {
		return nil, &LimitError{Limit: "AgentMissionsOpenPerAccount", Max: api.AgentMissionsOpenPerAccount, Observed: int(open)}
	}
	t := &missionTx{s: s, tx: tx, a: a, now: now, reserved: reserved}
	starter := sqlc.InsertAgentMissionParticipantParams{Kind: ParticipantPerson, AccountID: eventID(a.AccountID)}
	if a.Person {
		email, err := s.q.AgentMissionAccountEmail(ctx, tx, eventID(a.AccountID))
		if err != nil {
			return nil, err
		}
		local, _, _ := strings.Cut(email, "@")
		starter.Name = t.freeName(local)
	} else {
		starter.Kind, starter.KeyPrincipal, starter.Name = ParticipantKey, eventID(a.KeyPrincipal), t.freeName(a.KeyName)
	}
	l := in.Limits
	t.m, err = s.q.InsertRootlessAgentMission(ctx, tx, sqlc.InsertRootlessAgentMissionParams{AccountID: eventID(owner), OrgID: eventID(in.OrgID),
		Title: in.Title, MaxDepth: int32(l.MaxDepth), MaxThreads: int32(l.MaxThreads), MaxHandoffs: int32(l.MaxHandoffs), MaxJobs: int32(l.MaxJobs),
		AllowRevisits: l.AllowRevisits, CreatedAt: eventTime(now), DeadlineAt: eventTime(now.Add(in.Lifetime)), BudgetCents: in.BudgetCents,
		StartedBy: eventID(a.AccountID), StartedKey: starter.KeyPrincipal, StartedName: starter.Name})
	if err != nil {
		return nil, err
	}
	self, err := t.add(ctx, starter)
	if err != nil {
		return nil, err
	}
	t.acc.self = &self
	return t, s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: t.m.ID, At: eventTime(now), Kind: "started"})
}

// MissionOrgForStart is the shared organization a person may start missions
// in, by slug.
func (s *Store) MissionOrgForStart(ctx context.Context, accountID, slug string) (string, error) {
	id, err := s.q.AgentMissionOrgForStart(ctx, s.pool, sqlc.AgentMissionOrgForStartParams{Slug: slug, AccountID: eventID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: org: you cannot start missions in an organization with this slug", ErrMissionInput)
	}
	return id.String(), err
}

// ReadableMission checks that the actor may read the mission and returns
// the account that owns it.
func (s *Store) ReadableMission(ctx context.Context, a MissionActor, id string) (string, error) {
	m, _, err := s.readMission(ctx, a, id)
	return m.AccountID.String(), err
}

func (s *Store) readMission(ctx context.Context, a MissionActor, id string) (sqlc.AgentMission, missionAccess, error) {
	m, err := s.q.AgentMission(ctx, s.pool, eventID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, missionAccess{}, ErrNotFound
	}
	if err != nil {
		return m, missionAccess{}, err
	}
	acc, err := s.access(ctx, s.pool, m, a)
	return m, acc, err
}

// ManagedMission checks that the actor may cancel, finish or raise the
// budget of the mission and returns the account that owns it.
func (s *Store) ManagedMission(ctx context.Context, a MissionActor, id string) (string, error) {
	m, acc, err := s.readMission(ctx, a, id)
	if err != nil {
		return "", err
	}
	if !acc.manage {
		return "", ErrMissionManage
	}
	return m.AccountID.String(), nil
}

// ReadableMissions pages the missions the actor may read, newest first.
func (s *Store) ReadableMissions(ctx context.Context, a MissionActor, stateFilter, before string, limit int, now time.Time) ([]MissionView, error) {
	p := sqlc.ListReadableAgentMissionsParams{AccountID: eventID(a.AccountID), Person: a.Person, Owner: a.Person || !a.AgentKey,
		StateFilter: stateFilter, AsOf: eventTime(now), MaxRows: int32(limit)}
	if !a.Person {
		p.KeyPrincipal = eventID(a.KeyPrincipal)
	}
	if before != "" {
		if _, err := s.ReadableMission(ctx, a, before); err != nil {
			return nil, err
		}
		p.Before = eventID(before)
	}
	rows, err := s.q.ListReadableAgentMissions(ctx, s.pool, p)
	if err != nil {
		return nil, err
	}
	out := make([]MissionView, 0, len(rows))
	for _, m := range rows {
		v, err := s.missionView(ctx, s.pool, m, sqlc.AgentMissionThread{}, now)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// FinishRootlessMission finishes a mission no hosted thread is the root of.
// Its open tasks are cancelled.
func (s *Store) FinishRootlessMission(ctx context.Context, a MissionActor, id string, now time.Time) (MissionView, error) {
	owner, err := s.ManagedMission(ctx, a, id)
	if err != nil {
		return MissionView{}, err
	}
	m, err := s.q.AgentMission(ctx, s.pool, eventID(id))
	if err != nil {
		return MissionView{}, err
	}
	if m.RootEndpoint.Valid {
		return MissionView{}, fmt.Errorf("%w: the thread that started this mission finishes it; you can cancel it", ErrMissionInput)
	}
	return s.closeAccountMission(ctx, owner, id, MissionFinished, now)
}

// MissionInvite adds one participant: a profile of the caller's own login,
// an API key by ID, or a hosted app by slug.
type MissionInvite struct {
	Profile, KeyID, App string
	// Name overrides the key's label or the app's slug.
	Name string
}

// InviteToMission adds a participant. Only a person can.
func (s *Store) InviteToMission(ctx context.Context, a MissionActor, id string, in MissionInvite, now time.Time) (MissionParticipant, error) {
	var out MissionParticipant
	a.Profile = ""
	err := s.workOn(ctx, id, a, now, func(t *missionTx) error {
		if !a.Person {
			return ErrMissionPeopleOnly
		}
		p, err := t.invite(ctx, in)
		if err != nil {
			return err
		}
		p.AddedBy = t.acc.self.Name
		if in.Profile != "" && t.acc.find(func(o sqlc.AgentMissionParticipant) bool {
			return o.Kind == ParticipantProfile && o.Name == p.Name && o.AccountID == p.AccountID
		}) != nil {
			out = t.acc.participant(*t.acc.find(func(o sqlc.AgentMissionParticipant) bool { return o.Name == p.Name }))
			return nil // joining again under the same name
		}
		r, err := t.add(ctx, p)
		out = t.acc.participant(r)
		return err
	})
	return out, err
}

func (t *missionTx) invite(ctx context.Context, in MissionInvite) (sqlc.InsertAgentMissionParticipantParams, error) {
	var p sqlc.InsertAgentMissionParticipantParams
	name := in.Name
	switch {
	case in.Profile != "" && in.KeyID == "" && in.App == "":
		p.Kind, p.AccountID, name = ParticipantProfile, eventID(t.a.AccountID), in.Profile
	case in.KeyID != "" && in.Profile == "" && in.App == "":
		k, err := t.s.q.AgentMissionInviteKey(ctx, t.tx, sqlc.AgentMissionInviteKeyParams{ID: eventID(in.KeyID), AsOf: eventTime(t.now),
			AccountID: eventID(t.a.AccountID), OrgID: t.m.OrgID})
		if errors.Is(err, pgx.ErrNoRows) {
			return p, fmt.Errorf("%w: key: no usable key with this ID in your account or the mission's organization", ErrMissionInput)
		}
		if err != nil {
			return p, err
		}
		if p.Kind, p.AccountID, p.KeyPrincipal = ParticipantKey, k.AccountID, k.RunsPrincipalID; name == "" {
			name = t.freeName(k.Label)
		}
	case in.App != "" && in.Profile == "" && in.KeyID == "":
		app, err := t.s.q.AgentMissionInviteApp(ctx, t.tx, sqlc.AgentMissionInviteAppParams{Slug: in.App, AccountID: t.m.AccountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return p, fmt.Errorf("%w: app: the account that owns the mission has no such app", ErrMissionInput)
		}
		if err != nil {
			return p, err
		}
		if p.Kind, p.AccountID, p.AppID = ParticipantApp, app.AccountID, app.ID; name == "" {
			name = t.freeName(app.Slug)
		}
	default:
		return p, fmt.Errorf("%w: name exactly one of as, key and app", ErrMissionInput)
	}
	if p.Name = name; !participantName.MatchString(name) {
		return p, fmt.Errorf("%w: a name is 1-64 lowercase letters, digits, dots, underscores or hyphens", ErrMissionInput)
	}
	return p, nil
}

func (a *missionAccess) participant(p sqlc.AgentMissionParticipant) MissionParticipant {
	out := MissionParticipant{Name: p.Name, Kind: p.Kind, AddedBy: p.AddedBy, JoinedAt: p.JoinedAt.Time.UTC()}
	if p.Kind == ParticipantProfile {
		if person := a.find(func(o sqlc.AgentMissionParticipant) bool {
			return o.Kind == ParticipantPerson && o.AccountID == p.AccountID
		}); person != nil {
			out.Via = person.Name
		}
	}
	return out
}

// MissionParticipants lists who takes part.
func (s *Store) MissionParticipants(ctx context.Context, a MissionActor, id string) ([]MissionParticipant, error) {
	m, acc, err := s.readMission(ctx, a, id)
	if err != nil {
		return nil, err
	}
	out := make([]MissionParticipant, 0, len(acc.parts))
	for _, p := range acc.parts {
		out = append(out, acc.participant(p))
	}
	return out, s.withWorkers(ctx, m.ID, &acc, out)
}

// RemoveMissionParticipant takes a participant off the mission. Its claims
// end at once and its tasks go back to the others. Only a person can.
func (s *Store) RemoveMissionParticipant(ctx context.Context, a MissionActor, id, name string, now time.Time) error {
	a.Profile = ""
	return s.workOn(ctx, id, a, now, func(t *missionTx) error {
		if !a.Person {
			return ErrMissionPeopleOnly
		}
		p := t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Name == name })
		if p == nil {
			return ErrNotFound
		}
		held, err := s.q.AgentMissionTasksClaimedBy(ctx, t.tx, sqlc.AgentMissionTasksClaimedByParams{MissionID: t.m.ID, ParticipantID: p.ID})
		if err != nil {
			return err
		}
		for _, task := range held {
			if err := t.endClaim(ctx, task, "removed", taskChange{state: TaskReady, body: name + " was removed from the mission"}); err != nil {
				return err
			}
		}
		if err := s.q.ClearAgentMissionTaskAssignee(ctx, t.tx, sqlc.ClearAgentMissionTaskAssigneeParams{MissionID: t.m.ID, ParticipantID: p.ID}); err != nil {
			return err
		}
		return s.q.RemoveAgentMissionParticipant(ctx, t.tx, sqlc.RemoveAgentMissionParticipantParams{ID: p.ID, AsOf: eventTime(now)})
	})
}

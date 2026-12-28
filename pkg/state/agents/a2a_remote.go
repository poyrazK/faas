package agents

// ADR-20261218143724 slice 5c: outside A2A agents a calling organization
// allows, and the outbound tasks its agents send them. An outbound task is
// a handoff of the sending thread whose recipient columns name the sending
// app (they reference apps and endpoints); recipient_app is "a2a:<name>"
// and recipient_call, once the outside agent answers, its task id. apid
// sends, polls and cancels it in the handoff delivery pass.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A2ARemotePrefix marks a handoff target that is an outside A2A agent the
// sender's organization allows: "a2a:<name>".
const A2ARemotePrefix = "a2a:"

const (
	A2AAuthNone              = "none"
	A2AAuthAPIKey            = "api_key"
	A2AAuthBearer            = "bearer"
	A2AAuthClientCredentials = "oauth_client_credentials"
)

var (
	// ErrA2ARemoteExists is a second live allowance with one name.
	ErrA2ARemoteExists = errors.New("this organization already allows an outside agent with this name; revoke it first or pick another name")
	// ErrA2ARemoteChanged refuses a task to an outside agent whose card
	// changed since it was allowed.
	ErrA2ARemoteChanged = errors.New("the outside agent's card changed since it was allowed; an owner or admin must review it with `gregale agent remote update --accept-card` before new tasks")
	// ErrA2AOutboundContract refuses an output contract on a task to an
	// outside agent, which cannot be held to it.
	ErrA2AOutboundContract = errors.New("tasks to outside agents take no result_schema or required files")
	// ErrA2ANotOutbound is gregale_answer_handoff on a handoff that is not
	// the caller's task to an outside agent.
	ErrA2ANotOutbound = errors.New("only the sender of a task to an outside agent answers its questions")
)

// A2ARemote is an organization's allowance for one outside A2A agent.
type A2ARemote struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	CardURL         string    `json:"card_url"`
	EndpointURL     string    `json:"endpoint_url"`
	CardDigest      string    `json:"card_digest"`
	Skills          []string  `json:"skills"`
	Approval        string    `json:"approval"`
	FirstApprovedAt time.Time `json:"first_approved_at,omitzero"`
	EstimateCents   int64     `json:"estimate_cents"`
	AuthScheme      string    `json:"auth_scheme"`
	AuthHeader      string    `json:"auth_header,omitempty"`
	TokenURL        string    `json:"token_url,omitempty"`
	ClientID        string    `json:"client_id,omitempty"`
	Scopes          string    `json:"scopes,omitempty"`
	// SecretGroup and SecretKey name the organization's secret group value
	// sent as the credential, opened by secretd for each call (slice 5c-2).
	SecretGroup string `json:"secret_group,omitempty"`
	SecretKey   string `json:"secret_key,omitempty"`
	// ChangedDigest is the digest of a newer card seen since; new tasks are
	// refused until the card is accepted again.
	ChangedDigest string    `json:"changed_digest,omitempty"`
	ChangedAt     time.Time `json:"changed_at,omitzero"`
	CreatedAt     time.Time `json:"created_at"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`
}

// A2ARemoteAuth is the credential sent to the outside agent. Secret is the
// API key, bearer token or OAuth client secret; it is sealed at rest and
// never shown again. Instead of Secret, SecretGroup and SecretKey may name
// a value of a secret group SecretAccount owns.
type A2ARemoteAuth struct {
	Scheme, Header, TokenURL, ClientID, Scopes string
	Secret                                     []byte
	SecretAccount, SecretGroup, SecretKey      string
}

// A2ARemoteCard is a fetched card: the canonical JSON, its digest, the
// JSON-RPC endpoint and the skill ids.
type A2ARemoteCard struct {
	JSON        []byte
	Digest      string
	EndpointURL string
	Skills      []string
}

type A2ARemoteIn struct {
	AccountID, OrgID, Name, CardURL, Approval, CreatedBy string
	Card                                                 A2ARemoteCard
	EstimateCents                                        int64
	Auth                                                 A2ARemoteAuth
}

// A2ARemoteUpdate changes a live allowance; nil fields stay.
type A2ARemoteUpdate struct {
	Approval      *string
	EstimateCents *int64
	// Card re-pins the outside agent's current card.
	Card *A2ARemoteCard
	Auth *A2ARemoteAuth
}

// A2ARemoteSecret is a remote with its credential opened, for the client.
// A remote whose credential is a secret group value has no Secret here:
// SecretAccount names the group's owner and the caller asks secretd.
type A2ARemoteSecret struct {
	A2ARemote
	AccountID     string
	SecretAccount string
	Secret        []byte
	// Streaming is the pinned card's capabilities.streaming.
	Streaming bool
}

func a2aRemoteRow(r sqlc.AgentA2aRemote) A2ARemote {
	return A2ARemote{ID: r.ID.String(), Name: r.Name, CardURL: r.CardUrl, EndpointURL: r.EndpointUrl, CardDigest: r.CardDigest,
		Skills: nonNil(r.Skills), Approval: r.Approval, FirstApprovedAt: r.FirstApprovedAt.Time.UTC(), EstimateCents: r.EstimateCents,
		AuthScheme: r.AuthScheme, AuthHeader: r.AuthHeader, TokenURL: r.TokenUrl, ClientID: r.ClientID, Scopes: r.Scopes,
		SecretGroup: r.SecretGroup, SecretKey: r.SecretKey, ChangedDigest: r.ChangedDigest, ChangedAt: r.ChangedAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(), RevokedAt: r.RevokedAt.Time.UTC()}
}

func (s *Store) sealA2ACredential(accountID, id string, secret []byte) ([]byte, error) {
	if len(secret) == 0 {
		return nil, nil
	}
	return s.payloads.Seal("a2a-remote-credential", secret, api.AgentA2ACredentialMaxBytes, accountID, id)
}

// CreateA2ARemote allows an outside A2A agent for an organization's agents.
func (s *Store) CreateA2ARemote(ctx context.Context, in A2ARemoteIn) (A2ARemote, error) {
	id := uuid.New().String()
	sealed, err := s.sealA2ACredential(in.AccountID, id, in.Auth.Secret)
	if err != nil {
		return A2ARemote{}, err
	}
	var r sqlc.AgentA2aRemote
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.CountAgentA2ARemotes(ctx, tx, eventID(in.OrgID))
		if err != nil {
			return err
		}
		if n >= api.AgentA2ARemotesPerOrg {
			return &LimitError{Limit: "AgentA2ARemotesPerOrg", Max: api.AgentA2ARemotesPerOrg, Observed: int(n) + 1}
		}
		r, err = s.q.InsertAgentA2ARemote(ctx, tx, sqlc.InsertAgentA2ARemoteParams{ID: eventID(id), AccountID: eventID(in.AccountID),
			OrgID: eventID(in.OrgID), Name: in.Name, CardUrl: in.CardURL, EndpointUrl: in.Card.EndpointURL, Card: in.Card.JSON,
			CardDigest: in.Card.Digest, Skills: nonNil(in.Card.Skills), Approval: in.Approval, EstimateCents: in.EstimateCents,
			AuthScheme: in.Auth.Scheme, AuthHeader: in.Auth.Header, TokenUrl: in.Auth.TokenURL, ClientID: in.Auth.ClientID,
			Scopes: in.Auth.Scopes, Credential: sealed, SecretAccount: eventID(in.Auth.SecretAccount), SecretGroup: in.Auth.SecretGroup,
			SecretKey: in.Auth.SecretKey, CreatedBy: eventID(in.CreatedBy)})
		return err
	})
	if uniqueViolation(err) {
		return A2ARemote{}, ErrA2ARemoteExists
	}
	if err != nil {
		return A2ARemote{}, err
	}
	return a2aRemoteRow(r), nil
}

// A2ARemotes returns an organization's outside agents, newest first.
func (s *Store) A2ARemotes(ctx context.Context, orgID string) ([]A2ARemote, error) {
	rows, err := s.q.ListAgentA2ARemotes(ctx, s.pool, eventID(orgID))
	if err != nil {
		return nil, err
	}
	out := make([]A2ARemote, 0, len(rows))
	for _, r := range rows {
		out = append(out, a2aRemoteRow(r))
	}
	return out, nil
}

// OrgA2ARemote is one live allowance of the organization.
func (s *Store) OrgA2ARemote(ctx context.Context, orgID, id string) (A2ARemote, error) {
	r, err := s.q.OrgAgentA2ARemote(ctx, s.pool, sqlc.OrgAgentA2ARemoteParams{ID: eventID(id), OrgID: eventID(orgID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ARemote{}, ErrNotFound
	}
	if err != nil {
		return A2ARemote{}, err
	}
	return a2aRemoteRow(r), nil
}

// UpdateA2ARemote changes a live allowance. Accepting a new card clears a
// recorded change; open tasks run on either way.
func (s *Store) UpdateA2ARemote(ctx context.Context, orgID, id string, u A2ARemoteUpdate) (A2ARemote, error) {
	cur, err := s.q.OrgAgentA2ARemote(ctx, s.pool, sqlc.OrgAgentA2ARemoteParams{ID: eventID(id), OrgID: eventID(orgID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ARemote{}, ErrNotFound
	}
	if err != nil {
		return A2ARemote{}, err
	}
	p := sqlc.UpdateAgentA2ARemoteParams{ID: cur.ID, OrgID: cur.OrgID}
	if u.Approval != nil {
		p.Approval = pgtype.Text{String: *u.Approval, Valid: true}
	}
	if u.EstimateCents != nil {
		p.EstimateCents = pgtype.Int8{Int64: *u.EstimateCents, Valid: true}
	}
	if c := u.Card; c != nil {
		p.Card, p.Skills = c.JSON, nonNil(c.Skills)
		p.CardDigest = pgtype.Text{String: c.Digest, Valid: true}
		p.EndpointUrl = pgtype.Text{String: c.EndpointURL, Valid: true}
	}
	if a := u.Auth; a != nil {
		p.SetAuth, p.AuthScheme, p.AuthHeader, p.TokenUrl, p.ClientID, p.Scopes = true, a.Scheme, a.Header, a.TokenURL, a.ClientID, a.Scopes
		p.SecretAccount, p.SecretGroup, p.SecretKey = eventID(a.SecretAccount), a.SecretGroup, a.SecretKey
		if p.Credential, err = s.sealA2ACredential(cur.AccountID.String(), id, a.Secret); err != nil {
			return A2ARemote{}, err
		}
	}
	r, err := s.q.UpdateAgentA2ARemote(ctx, s.pool, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ARemote{}, ErrNotFound
	}
	if err != nil {
		return A2ARemote{}, err
	}
	return a2aRemoteRow(r), nil
}

// RevokeA2ARemote ends an allowance; its open tasks are cancelled on their
// next read and the outside agent is asked to cancel them.
func (s *Store) RevokeA2ARemote(ctx context.Context, orgID, id string, now time.Time) (A2ARemote, error) {
	r, err := s.q.RevokeAgentA2ARemote(ctx, s.pool, sqlc.RevokeAgentA2ARemoteParams{At: eventTime(now), ID: eventID(id), OrgID: eventID(orgID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ARemote{}, ErrNotFound
	}
	if err != nil {
		return A2ARemote{}, err
	}
	return a2aRemoteRow(r), nil
}

// A2ARemoteForTask is the allowance behind an outbound task with its
// credential opened, revoked or not.
func (s *Store) A2ARemoteForTask(ctx context.Context, remoteID string) (A2ARemoteSecret, error) {
	r, err := s.q.AgentA2ARemote(ctx, s.pool, eventID(remoteID))
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ARemoteSecret{}, ErrNotFound
	}
	if err != nil {
		return A2ARemoteSecret{}, err
	}
	secret, err := s.payloads.Open(ctx, "a2a-remote-credential", r.Credential, r.AccountID.String(), r.ID.String())
	if err != nil {
		return A2ARemoteSecret{}, err
	}
	out := A2ARemoteSecret{A2ARemote: a2aRemoteRow(r), AccountID: r.AccountID.String(), Secret: secret}
	var card struct {
		Capabilities struct {
			Streaming bool `json:"streaming"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(r.Card, &card) == nil {
		out.Streaming = card.Capabilities.Streaming
	}
	if r.SecretAccount.Valid {
		out.SecretAccount = r.SecretAccount.String()
	}
	return out, nil
}

// MarkA2ARemoteChanged records that the outside agent now serves a card
// with another digest.
func (s *Store) MarkA2ARemoteChanged(ctx context.Context, remoteID, digest string, now time.Time) error {
	return s.q.MarkAgentA2ARemoteChanged(ctx, s.pool, sqlc.MarkAgentA2ARemoteChangedParams{ID: eventID(remoteID), Digest: digest, At: eventTime(now)})
}

// a2aRemoteRoute resolves "a2a:<name>" to the sender organization's live
// allowance. The outbound task records the sending app as its nominal
// recipient.
func (s *Store) a2aRemoteRoute(ctx context.Context, tx pgx.Tx, in HandoffOffer, now time.Time) (sqlc.AgentHandoffRouteRow, crossRoute, error) {
	o := in.Sender
	name := strings.TrimPrefix(in.Agent, A2ARemotePrefix)
	if !in.Outbound {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, ErrNotFound
	}
	if len(in.Contract.ResultSchema) > 0 || len(in.Contract.Publications) > 0 {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, ErrA2AOutboundContract
	}
	c, err := s.q.AgentA2ARemoteRoute(ctx, tx, sqlc.AgentA2ARemoteRouteParams{Name: name, SenderEndpoint: eventID(o.EndpointID), AccountID: eventID(o.AccountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, ErrNotFound
	}
	if err != nil {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, err
	}
	if c.ChangedAt.Valid {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, ErrA2ARemoteChanged
	}
	if in.Skill != "" && len(c.Skills) > 0 && !containsString(c.Skills, in.Skill) {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, fmt.Errorf("%w: name one of %v", ErrListingSkill, c.Skills)
	}
	open, err := s.q.CountOpenAgentA2AOutbound(ctx, tx, sqlc.CountOpenAgentA2AOutboundParams{RemoteID: c.RemoteID, AsOf: eventTime(now)})
	if err != nil {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, err
	}
	if open >= api.AgentA2AOutboundOpenPerRemote {
		return sqlc.AgentHandoffRouteRow{}, crossRoute{}, &LimitError{Limit: "AgentA2AOutboundOpenPerRemote", Max: api.AgentA2AOutboundOpenPerRemote, Observed: int(open) + 1}
	}
	cr := crossRoute{remote: c.RemoteID, skill: in.Skill, priceCents: c.EstimateCents}
	if c.Approval == ApprovalAlways || c.Approval == ApprovalFirst && !c.FirstApprovedAt.Valid {
		cr.holds = append(cr.holds, HoldCaller)
	}
	route := sqlc.AgentHandoffRouteRow{SenderID: c.SenderID, SenderApp: c.SenderApp, OrgID: c.OrgID, RecipientID: c.SenderID,
		RecipientEndpoint: c.SenderEndpoint}
	return route, cr, nil
}

func containsString(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}

// recheckA2ARemote cancels an open outbound task whose allowance was
// revoked. Only the sending thread reads an outbound task.
func (s *Store) recheckA2ARemote(ctx context.Context, r sqlc.AgentHandoff, h Handoff, now time.Time) (sqlc.AgentHandoff, Handoff, error) {
	rem, err := s.q.AgentA2ARemote(ctx, s.pool, r.A2aRemoteID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return r, h, err
	}
	if err == nil && !rem.RevokedAt.Valid || !h.FinishedAt.IsZero() && h.FinishedAt.Year() > 1 {
		return r, h, nil
	}
	cancelled, err := s.q.CancelRevokedAgentHandoff(ctx, s.pool, sqlc.CancelRevokedAgentHandoffParams{AsOf: eventTime(now), ID: r.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, h, nil
	}
	if err != nil {
		return r, h, err
	}
	return cancelled, handoffRow(cancelled), nil
}

// outboundTx runs an outbound transition with its mission timeline entry.
func (s *Store) outboundTx(ctx context.Context, kind string, fn func(pgx.Tx) (sqlc.AgentHandoff, error), now time.Time) (Handoff, error) {
	var r sqlc.AgentHandoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var e error
		if r, e = fn(tx); e != nil {
			return e
		}
		if e = s.q.InsertAgentMissionEstimate(ctx, tx, r.ID); e != nil {
			return e
		}
		state := r.State
		if kind != "" {
			state = kind
		}
		return s.q.InsertAgentMissionHandoffEvent(ctx, tx, sqlc.InsertAgentMissionHandoffEventParams{
			At: eventTime(now), Kind: "handoff_" + state, HandoffID: r.ID})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrHandoffConflict
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// AcceptA2AOutbound records that the outside agent took the task.
func (s *Store) AcceptA2AOutbound(ctx context.Context, id, taskID, remoteState string, pollAt, now time.Time) (Handoff, error) {
	return s.outboundTx(ctx, HandoffAccepted, func(tx pgx.Tx) (sqlc.AgentHandoff, error) {
		return s.q.AcceptAgentA2AOutbound(ctx, tx, sqlc.AcceptAgentA2AOutboundParams{ID: eventID(id), AsOf: eventTime(now),
			TaskID: taskID, RemoteState: remoteState, PollAt: eventTime(pollAt)})
	}, now)
}

// FinishA2AOutbound ends an outbound task with the outside agent's
// outcome. result is the JSON the sending thread reads; senderAccount
// keys its seal.
func (s *Store) FinishA2AOutbound(ctx context.Context, senderAccount, id, state string, result []byte, taskID, remoteState string, now time.Time) (Handoff, error) {
	body, err := s.payloads.Seal("handoff-result", result, 1280, senderAccount, id)
	if err != nil {
		return Handoff{}, err
	}
	return s.outboundTx(ctx, "", func(tx pgx.Tx) (sqlc.AgentHandoff, error) {
		return s.q.FinishAgentA2AOutbound(ctx, tx, sqlc.FinishAgentA2AOutboundParams{ID: eventID(id), AsOf: eventTime(now), FinalState: state,
			ResultBody: body, TaskID: taskID, RemoteState: remoteState})
	}, now)
}

// SetA2AOutboundPoll records the outside task's state and the next check.
func (s *Store) SetA2AOutboundPoll(ctx context.Context, id, remoteState string, pollAt time.Time) error {
	return s.q.SetAgentA2AOutboundPoll(ctx, s.pool, sqlc.SetAgentA2AOutboundPollParams{ID: eventID(id), RemoteState: remoteState, PollAt: eventTime(pollAt)})
}

// ClaimA2AOutbound leases handoffs to outside agents due for delivery.
func (s *Store) ClaimA2AOutbound(ctx context.Context, now, leaseUntil time.Time, limit int32) ([]Handoff, error) {
	return s.claimHandoffs(ctx, now, leaseUntil, limit, true)
}

// RetryA2AOutboundPoll ends a failed check's lease early, at retryAt.
func (s *Store) RetryA2AOutboundPoll(ctx context.Context, claimed Handoff, retryAt time.Time) error {
	return s.q.RetryAgentA2AOutboundPoll(ctx, s.pool, sqlc.RetryAgentA2AOutboundPollParams{ID: eventID(claimed.ID), Lease: claimed.lease,
		RetryAt: eventTime(retryAt)})
}

// ClaimA2AOutboundPolls leases open outbound tasks due for a check. A row
// that cannot be read is in the error; the others are returned with it.
func (s *Store) ClaimA2AOutboundPolls(ctx context.Context, now, leaseUntil time.Time, limit int32) ([]Handoff, error) {
	rows, err := s.q.ClaimAgentA2AOutboundPolls(ctx, s.pool, sqlc.ClaimAgentA2AOutboundPollsParams{AsOf: eventTime(now),
		LeaseUntil: eventTime(leaseUntil), MaxRows: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Handoff, 0, len(rows))
	var failures []error
	for _, r := range rows {
		h, err := s.openHandoff(ctx, r, handoffRow(r))
		if err != nil {
			failures = append(failures, fmt.Errorf("handoff %s: %w", r.ID, err))
			continue
		}
		h.lease = r.A2aPollAt
		out = append(out, h)
	}
	return out, errors.Join(failures...)
}

// AskA2AOutbound records the outside agent's question to the sending
// thread (slice 5c-2); the thread is told on the next delivery. A task
// still pending is accepted first.
func (s *Store) AskA2AOutbound(ctx context.Context, r Handoff, taskID, remoteState, key string, question []byte, pollAt, now time.Time) (Handoff, error) {
	if r.State == HandoffPending {
		var err error
		if r, err = s.AcceptA2AOutbound(ctx, r.ID, taskID, remoteState, pollAt, now); err != nil {
			return Handoff{}, err
		}
	}
	sealed, err := s.payloads.Seal("a2a-question", question, api.AgentHandoffBodyMaxBytes, r.Sender.AccountID, r.ID, strconv.Itoa(r.InputTurns+1))
	if err != nil {
		return Handoff{}, err
	}
	row, err := s.q.AskAgentA2AOutbound(ctx, s.pool, sqlc.AskAgentA2AOutboundParams{Question: sealed, QuestionKey: key, RemoteState: remoteState,
		PollAt: eventTime(pollAt), AsOf: eventTime(now), ID: eventID(r.ID), Turns: int32(r.InputTurns)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrHandoffConflict
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, row, handoffRow(row))
}

// AnswerA2AOutbound records the sending thread's answer to the outside
// agent's pending question; apid sends it on the next delivery.
func (s *Store) AnswerA2AOutbound(ctx context.Context, o EventOwner, id string, answer []byte, now time.Time) (Handoff, error) {
	h, err := s.Handoff(ctx, o, id, now)
	if err != nil {
		return Handoff{}, err
	}
	switch {
	case h.Remote == "" || !h.Sender.matches(o):
		return Handoff{}, ErrA2ANotOutbound
	case h.State != HandoffAccepted || !h.FinishedAt.IsZero() || h.Answered >= h.InputTurns:
		return Handoff{}, ErrA2ANoQuestion
	}
	sealed, err := s.payloads.Seal("a2a-answer", answer, api.AgentHandoffBodyMaxBytes, h.Sender.AccountID, h.ID, strconv.Itoa(h.InputTurns))
	if err != nil {
		return Handoff{}, err
	}
	row, err := s.q.AnswerAgentA2AOutbound(ctx, s.pool, sqlc.AnswerAgentA2AOutboundParams{Answer: sealed, AsOf: eventTime(now), ID: eventID(id),
		Turns: int32(h.InputTurns)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrA2ANoQuestion
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, row, handoffRow(row))
}

// ThreadArtifact is one artifact the thread can read, owned or shared.
func (s *Store) ThreadArtifact(ctx context.Context, o EventOwner, id string) (Artifact, error) {
	rows, err := s.q.ListAgentArtifacts(ctx, s.pool, sqlc.ListAgentArtifactsParams{AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID),
		ThreadID: o.ThreadID, IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
		ArtifactID: id, PageSize: 2})
	if err != nil {
		return Artifact{}, err
	}
	if len(rows) != 1 {
		return Artifact{}, ErrNotFound
	}
	receipt, err := decodeArtifactReceipt(rows[0].Receipt)
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{AgentArtifactReceipt: receipt, ID: rows[0].ID.String(), Name: rows[0].Name, Owned: rows[0].Owned}, nil
}

// PrepareA2AOutboundFiles records the file parts an outside agent returned
// on an outbound task (slice 5c-2), once per name: a retried completion
// finds the rows it made. They are read by the sending thread once the task
// completed, live as long as the task record and are not counted in the
// account's file quota.
func (s *Store) PrepareA2AOutboundFiles(ctx context.Context, handoffID string, names []string) ([]A2AFile, error) {
	var out []A2AFile
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.q.LockAgentHandoff(ctx, tx, eventID(handoffID))
		if err != nil {
			return err
		}
		if !r.A2aRemoteID.Valid {
			return ErrNotFound
		}
		existing, err := s.q.ListAgentA2AFiles(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, f := range existing {
			have[f.Name] = true
		}
		var missing []string
		for _, n := range names {
			if !have[n] {
				missing = append(missing, n)
			}
		}
		if err := s.insertA2AFiles(ctx, tx, r, missing); err != nil {
			return err
		}
		rows, err := s.q.ListAgentA2AFiles(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			f := A2AFile{ID: row.ID.String(), Name: row.Name, Ready: row.CopyReceipt != nil}
			if f.Ready {
				if f.AgentArtifactReceipt, err = decodeArtifactReceipt(row.CopyReceipt); err != nil {
					return err
				}
			}
			out = append(out, f)
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return out, err
}

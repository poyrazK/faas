package agents

// ADR-20261214085700. Only the two original inbox threads participate. A
// transition replaces the pending notification atomically. A worker can
// coalesce progress updates but cannot acknowledge a later terminal state.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

const (
	HandoffPending   = "pending"
	HandoffAccepted  = "accepted"
	HandoffCompleted = "completed"
	HandoffCancelled = "cancelled"
	HandoffExpired   = "expired"
	// HandoffDeclined is the receiver refusing the work (ADR-20261218143724
	// §2.3), A2A's "rejected".
	HandoffDeclined  = "declined"
	handoffRetention = api.AgentHandoffRetentionSeconds * time.Second
)

var ErrHandoffConflict = errors.New("handoff state or call ID conflict")

type HandoffParty struct {
	EventOwner
	App, CallID string
	IssuedAt    time.Time
}

type Handoff struct {
	ID, State                                    string
	Sender, Recipient                            HandoffParty
	CreatedAt, ExpiresAt, AcceptedAt, FinishedAt time.Time
	Request, Result                              []byte
	// The output contract completion must meet (ADR-20261218143724 §2.3).
	ResultSchema      []byte
	RequiredArtifacts []string
	// OtherAccount marks a handoff to another account's listed agent
	// (§3); Holds are the approvals it still waits for.
	OtherAccount bool
	Holds        []string
	// ShareTopics are the mission's "members" topics the receiving
	// outside member may use (slice 3b).
	ShareTopics []string
	// Skill and PriceCents are the card skill and its price, snapshotted
	// at offer (slice 3c). A paid handoff reserves its price against the
	// allowance and the mission budget until it ends, and is charged to the
	// calling organization only once completed.
	Skill      string
	PriceCents int64
	// A2AConsumer and ContextID mark an inbound A2A task (slice 5a): the
	// sender is that API consumer of the receiving app, not a thread.
	A2AConsumer, ContextID string
	// Input-required (slice 5b): Question is the receiving agent's latest
	// question to the A2A caller, Answer the caller's latest reply (the
	// JSON of a handoff request). InputTurns counts questions, Answered
	// answers, and AnswersDelivered answers delivered to the thread.
	Question, Answer []byte
	AnswerMessage    string
	// QuestionKey identifies an outbound task's latest question from the
	// outside agent (slice 5c-2).
	QuestionKey                            string
	InputTurns, Answered, AnswersDelivered int
	// InputFiles are an A2A task's ready file parts (slice 5b-2).
	InputFiles []A2AFile
	// Remote marks an outbound task to an outside A2A agent (slice 5c): the
	// allowance's id. Recipient.CallID is the outside task's id once it
	// answered; RemoteState its last A2A state.
	Remote, RemoteState string
	// lease is the claim a delivery or poll holds.
	lease pgtype.Timestamptz
}

type HandoffOffer struct {
	Sender   HandoffParty
	Agent    string
	Request  []byte
	Lifetime time.Duration
	// Contract is the output contract; see agentcard.HandoffContract.
	Contract api.AgentSkillOutput
	// Skill is the card skill named by the offer, checked against a
	// listing's skills. CrossAccount allows resolving Agent to another
	// account's listed agent (the agent_cross_account flag).
	Skill        string
	CrossAccount bool
	// Outbound allows "a2a:<name>", an outside A2A agent the sender's
	// organization allows (the agent_a2a flag, slice 5c).
	Outbound bool
	// ShareTopics names mission topics to share with a receiving thread in
	// another account.
	ShareTopics []string
}

func handoffRow(r sqlc.AgentHandoff) Handoff {
	h := Handoff{
		ID: r.ID.String(), State: r.State,
		CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(),
		AcceptedAt: r.AcceptedAt.Time.UTC(), FinishedAt: r.FinishedAt.Time.UTC(),
		ResultSchema: r.ResultSchema, RequiredArtifacts: r.RequiredArtifacts,
		OtherAccount: r.RecipientAccountID.Valid, Holds: nonNil(r.Holds), ShareTopics: nonNil(r.ShareTopics),
		Skill: r.Skill, PriceCents: r.PriceCents, ContextID: r.A2aContextID,
		AnswerMessage: r.A2aAnswerMessage, QuestionKey: r.A2aQuestionKey, InputTurns: int(r.A2aTurns), Answered: int(r.A2aAnswered), AnswersDelivered: int(r.A2aDelivered),
	}
	if r.A2aConsumerID.Valid {
		h.A2AConsumer = r.A2aConsumerID.String()
	}
	if r.A2aRemoteID.Valid {
		h.Remote, h.RemoteState = r.A2aRemoteID.String(), r.A2aRemoteState
	}
	h.Sender = HandoffParty{App: r.SenderApp, CallID: r.SenderCall, IssuedAt: r.SenderIssuedAt.Time.UTC(),
		EventOwner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.SenderEndpoint.String(), ThreadID: r.SenderThread,
			IssuerOrg: r.SenderOrg, IssuerAccount: r.SenderAccount, IssuerRevision: r.SenderRevision}}
	recipientAccount := r.AccountID
	if r.RecipientAccountID.Valid {
		recipientAccount = r.RecipientAccountID
	}
	h.Recipient = HandoffParty{App: r.RecipientApp, CallID: r.RecipientCall, IssuedAt: r.RecipientIssuedAt.Time.UTC(),
		EventOwner: EventOwner{AccountID: recipientAccount.String(), EndpointID: r.RecipientEndpoint.String(), ThreadID: "handoff-" + h.ID,
			IssuerOrg: r.RecipientOrg, IssuerAccount: r.RecipientAccount, IssuerRevision: r.RecipientRevision}}
	if h.Recipient.CallID == "" {
		h.Recipient.IssuedAt = h.CreatedAt
	}
	return h
}

func (s *Store) openHandoff(ctx context.Context, r sqlc.AgentHandoff, h Handoff) (Handoff, error) {
	o := h.Sender
	request, err := s.payloads.Open(ctx, "handoff-request", r.RequestBody, o.AccountID, o.EndpointID, o.ThreadID, o.CallID)
	if err != nil {
		return Handoff{}, err
	}
	result, err := s.payloads.Open(ctx, "handoff-result", r.ResultBody, o.AccountID, h.ID)
	if err != nil {
		return Handoff{}, err
	}
	h.Request, h.Result = request, result
	if h.Question, err = s.payloads.Open(ctx, "a2a-question", r.A2aQuestion, o.AccountID, h.ID, strconv.Itoa(h.InputTurns)); err != nil {
		return Handoff{}, err
	}
	if h.Answer, err = s.payloads.Open(ctx, "a2a-answer", r.A2aAnswer, o.AccountID, h.ID, strconv.Itoa(h.Answered)); err != nil {
		return Handoff{}, err
	}
	if h.A2AConsumer != "" {
		files, err := s.A2AFiles(ctx, h.ID)
		if err != nil {
			return Handoff{}, err
		}
		for _, f := range files {
			if f.Ready {
				h.InputFiles = append(h.InputFiles, f)
			}
		}
	}
	return h, nil
}

func (p HandoffParty) matches(o EventOwner) bool {
	if p.AccountID != o.AccountID || p.EndpointID != o.EndpointID || p.ThreadID != o.ThreadID || !p.IssuedAt.After(o.RevokedBefore) {
		return false
	}
	// Before acceptance there is no recipient issuer to pin yet.
	return p.CallID == "" || p.IssuerOrg == o.IssuerOrg && p.IssuerAccount == o.IssuerAccount && p.IssuerRevision == o.IssuerRevision
}

func (s *Store) CreateHandoff(ctx context.Context, in HandoffOffer, now time.Time) (Handoff, error) {
	var out Handoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o := in.Sender
		if err := s.q.LockAgentHandoffs(ctx, tx, o.AccountID); err != nil {
			return err
		}
		r, err := s.q.AgentHandoffByCall(ctx, tx, sqlc.AgentHandoffByCallParams{
			SenderEndpoint: eventID(o.EndpointID), SenderThread: o.ThreadID, SenderCall: o.CallID})
		if err == nil {
			out, err = s.openHandoff(ctx, r, handoffRow(r))
			if err != nil {
				return err
			}
			if !out.Sender.matches(o.EventOwner) || out.Recipient.App != in.Agent ||
				out.ExpiresAt.Sub(out.CreatedAt) != in.Lifetime || !bytes.Equal(out.Request, in.Request) ||
				!bytes.Equal(out.ResultSchema, in.Contract.ResultSchema) || !slices.Equal(out.RequiredArtifacts, nonNil(in.Contract.Publications)) {
				return ErrHandoffConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = s.insertHandoff(ctx, tx, in, now)
		return err
	})
	if refusal := (*MissionRefusal)(nil); errors.As(err, &refusal) {
		s.recordRefusal(ctx, refusal, now)
	}
	return out, err
}

func (s *Store) insertHandoff(ctx context.Context, tx pgx.Tx, in HandoffOffer, now time.Time) (Handoff, error) {
	o := in.Sender
	route, cross, err := s.handoffRoute(ctx, tx, in, now)
	if err != nil {
		return Handoff{}, err
	}
	count, err := s.q.CountAgentHandoffs(ctx, tx, sqlc.CountAgentHandoffsParams{AccountID: eventID(o.AccountID), CreatedAt: eventTime(now.Add(-24 * time.Hour))})
	if err != nil {
		return Handoff{}, err
	}
	if count >= api.AgentHandoffsPerAccountPerDay {
		return Handoff{}, &LimitError{Limit: "AgentHandoffsPerAccountPerDay", Max: api.AgentHandoffsPerAccountPerDay, Observed: int(count)}
	}
	// ADR-20261218143724: a member thread's handoff is checked against its
	// mission, and the receiving thread joins the same mission.
	member, err := s.activeMember(ctx, tx, eventID(o.EndpointID), o.ThreadID, now)
	inMission := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, err
	}
	if len(in.ShareTopics) > 0 && (!inMission || member.Outside || !cross.listing.Valid) {
		return Handoff{}, ErrShareTopics
	}
	if inMission {
		if err := s.admitMissionHandoff(ctx, tx, member, route, in.Agent, cross.priceMillicents(), now); err != nil {
			return Handoff{}, err
		}
	}
	request, err := s.payloads.Seal("handoff-request", in.Request, 1280, o.AccountID, o.EndpointID, o.ThreadID, o.CallID)
	if err != nil {
		return Handoff{}, err
	}
	r, err := s.q.InsertAgentHandoff(ctx, tx, sqlc.InsertAgentHandoffParams{
		AccountID: eventID(o.AccountID), OrgID: route.OrgID, SenderAppID: route.SenderID, SenderApp: route.SenderApp,
		SenderEndpoint: eventID(o.EndpointID), SenderThread: o.ThreadID, SenderCall: o.CallID,
		SenderIssuedAt: eventTime(o.IssuedAt), SenderOrg: o.IssuerOrg, SenderAccount: o.IssuerAccount, SenderRevision: o.IssuerRevision,
		RecipientAppID: route.RecipientID, RecipientApp: in.Agent, RecipientEndpoint: route.RecipientEndpoint, RequestBody: request,
		CreatedAt: eventTime(now), ExpiresAt: eventTime(now.Add(in.Lifetime)),
		ResultSchema: in.Contract.ResultSchema, RequiredArtifacts: nonNil(in.Contract.Publications),
		RecipientAccountID: cross.account, ListingID: cross.listing, AllowanceID: cross.allowance, Holds: nonNil(cross.holds),
		ShareTopics: nonNil(in.ShareTopics), Skill: cross.skill, PriceCents: cross.priceCents, A2aRemoteID: cross.remote})
	if err != nil {
		return Handoff{}, err
	}
	if cross.market != nil {
		if err = s.market.ReserveHandoff(ctx, tx, r.ID.String(), *cross.market, now, r.ExpiresAt.Time); err != nil {
			return Handoff{}, marketRefusal(err)
		}
	}
	if inMission {
		if err = s.joinMission(ctx, tx, member, r, now); err != nil {
			return Handoff{}, err
		}
		// Shared topics are "members" topics, created now so the outside
		// member's access does not depend on who posts first.
		for _, topic := range in.ShareTopics {
			if _, err := s.ensureTopic(ctx, tx, member.MissionID, topic, TopicMembers, now); err != nil {
				return Handoff{}, err
			}
		}
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// Handoff rechecks the route on reads, writes and delivery. Reusing an app
// name or moving either app to a different org cannot redirect the work.
func (s *Store) Handoff(ctx context.Context, o EventOwner, id string, now time.Time) (Handoff, error) {
	r, err := s.q.FindAgentHandoff(ctx, s.pool, sqlc.FindAgentHandoffParams{ID: eventID(id), AccountID: eventID(o.AccountID),
		EndpointID: eventID(o.EndpointID), Cutoff: eventTime(now.Add(-handoffRetention))})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	h := handoffRow(r)
	if !h.Sender.matches(o) && !h.Recipient.matches(o) {
		return Handoff{}, ErrNotFound
	}
	// Pausing consumption stops offers and claims. The sender can still
	// inspect or cancel work, and receive results already committed.
	if r.A2aConsumerID.Valid {
		// The sender columns of an A2A task are nominal; only the
		// receiving thread reads it here. Its caller uses A2ATask.
		if !h.Recipient.matches(o) {
			return Handoff{}, ErrNotFound
		}
		return s.readA2A(ctx, r, false, now)
	} else if r.A2aRemoteID.Valid {
		// The recipient columns of an outbound task are nominal; only the
		// sending thread reads it.
		if !h.Sender.matches(o) {
			return Handoff{}, ErrNotFound
		}
		if r, h, err = s.recheckA2ARemote(ctx, r, h, now); err != nil {
			return Handoff{}, err
		}
	} else if r.ListingID.Valid {
		if r, h, err = s.recheckCrossAccount(ctx, r, h, o, now); err != nil {
			return Handoff{}, err
		}
	} else {
		route, err := s.q.AgentHandoffRoute(ctx, s.pool, sqlc.AgentHandoffRouteParams{
			SenderEndpoint: r.SenderEndpoint, AccountID: r.AccountID, Agent: r.RecipientApp, AllowPaused: h.Sender.matches(o)})
		if errors.Is(err, pgx.ErrNoRows) {
			return Handoff{}, ErrNotFound
		}
		if err != nil {
			return Handoff{}, err
		}
		if route.SenderID != r.SenderAppID || route.RecipientID != r.RecipientAppID || route.RecipientEndpoint != r.RecipientEndpoint || route.OrgID != r.OrgID {
			return Handoff{}, ErrNotFound
		}
	}
	// Reads at the deadline must agree with writes even before the sweep.
	if h.FinishedAt.IsZero() && !now.Before(h.ExpiresAt) {
		h.State, h.FinishedAt = HandoffExpired, h.ExpiresAt
		if !h.FinishedAt.After(now.Add(-handoffRetention)) {
			return Handoff{}, ErrNotFound
		}
	}
	return s.openHandoff(ctx, r, h)
}

type HandoffAction struct {
	Actor     HandoffParty
	ID, State string
	Result    []byte
	// Output is the completion's result value, checked against the
	// contract's result_schema. Files maps each required file name to an
	// artifact the receiving thread owns; completion shares them.
	Output json.RawMessage
	Files  map[string]string
}

// HandoffContractError is a completion that does not meet the handoff's
// output contract. The handoff stays accepted until its deadline.
type HandoffContractError struct {
	Errors    []string
	ExpiresAt time.Time
}

func (e *HandoffContractError) Error() string {
	return "the result does not meet the handoff's output contract: " + strings.Join(e.Errors, "; ")
}

// ApplyHandoff uses conditional updates. A concurrent cancellation wins
// against a completion or vice versa, never both. No inbox I/O holds a lock.
func (s *Store) ApplyHandoff(ctx context.Context, a HandoffAction, now time.Time) (Handoff, error) {
	o := a.Actor
	h, err := s.Handoff(ctx, o.EventOwner, a.ID, now)
	if err != nil {
		return Handoff{}, err
	}
	switch a.State {
	case HandoffAccepted, HandoffCompleted, HandoffDeclined:
		if !h.Recipient.matches(o.EventOwner) {
			return Handoff{}, ErrNotFound
		}
	case HandoffCancelled:
		if !h.Sender.matches(o.EventOwner) {
			return Handoff{}, ErrNotFound
		}
	default:
		return Handoff{}, ErrHandoffConflict
	}
	if handoffReplay(h, a) {
		return h, nil
	}
	var result []byte
	if a.State != HandoffAccepted {
		if a.State == HandoffCompleted && h.State != HandoffAccepted {
			return Handoff{}, ErrHandoffConflict
		}
		if a.State == HandoffCompleted {
			if err := checkContract(h, a); err != nil {
				return Handoff{}, err
			}
		}
		// The sender's account keys the result: the receiver may be in
		// another account (ADR-20261218143724 §3).
		if result, err = s.payloads.Seal("handoff-result", a.Result, 1280, h.Sender.AccountID, h.ID); err != nil {
			return Handoff{}, err
		}
	}
	var r sqlc.AgentHandoff
	// The transition and its mission timeline entry commit together.
	err = s.handoffTx(ctx, a, func(tx pgx.Tx) error {
		var e error
		if a.State == HandoffCompleted && len(a.Files) > 0 {
			share := s.shareHandoffFiles
			if h.OtherAccount {
				share = s.checkHandoffCopies
			}
			if e = share(ctx, tx, h, a); e != nil {
				return e
			}
		}
		if a.State == HandoffAccepted {
			r, e = s.q.AcceptAgentHandoff(ctx, tx, sqlc.AcceptAgentHandoffParams{
				ID: eventID(h.ID), AsOf: eventTime(now), CallID: o.CallID, IssuedAt: eventTime(o.IssuedAt),
				IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, Revision: o.IssuerRevision})
		} else {
			r, e = s.q.FinishAgentHandoff(ctx, tx, sqlc.FinishAgentHandoffParams{
				ID: eventID(h.ID), AsOf: eventTime(now), FinalState: a.State, ResultBody: result})
		}
		if e != nil {
			return e
		}
		if a.State == HandoffCompleted && h.PriceCents > 0 {
			if e = s.chargeHandoff(ctx, tx, r); e != nil {
				return e
			}
		}
		return s.q.InsertAgentMissionHandoffEvent(ctx, tx, sqlc.InsertAgentMissionHandoffEventParams{
			At: eventTime(now), Kind: "handoff_" + a.State, HandoffID: r.ID})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		h, err = s.Handoff(ctx, o.EventOwner, a.ID, now)
		if err == nil && !handoffReplay(h, a) {
			return Handoff{}, ErrHandoffConflict
		}
		return h, err
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

func handoffReplay(h Handoff, a HandoffAction) bool {
	if a.State == HandoffAccepted {
		return h.Recipient.CallID == a.Actor.CallID && h.Recipient.matches(a.Actor.EventOwner)
	}
	return h.State == a.State && bytes.Equal(h.Result, a.Result)
}

// ClaimHandoffs leases due handoffs for 30 seconds; the ones to outside A2A
// agents are ClaimA2AOutbound's.
func (s *Store) ClaimHandoffs(ctx context.Context, now time.Time, limit int32) ([]Handoff, error) {
	return s.claimHandoffs(ctx, now, now.Add(30*time.Second), limit, false)
}

// claimHandoffs reports a row it cannot read in the error and returns the
// others with it, so one bad row does not hold up its batch.
func (s *Store) claimHandoffs(ctx context.Context, now, leaseUntil time.Time, limit int32, outside bool) ([]Handoff, error) {
	if err := s.q.SweepAgentHandoffs(ctx, s.pool, sqlc.SweepAgentHandoffsParams{
		AsOf: eventTime(now), Cutoff: eventTime(now.Add(-handoffRetention))}); err != nil {
		return nil, err
	}
	rows, err := s.q.ClaimAgentHandoffs(ctx, s.pool, sqlc.ClaimAgentHandoffsParams{AsOf: eventTime(now), LeaseUntil: eventTime(leaseUntil),
		Outside: outside, MaxRows: limit})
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
		h.lease = r.NextAttemptAt
		out = append(out, h)
	}
	return out, errors.Join(failures...)
}

// MarkHandoffDelivered ends a claimed handoff's delivery. A transition, a
// question or an answer that arrived meanwhile scheduled its own delivery,
// which stays due.
func (s *Store) MarkHandoffDelivered(ctx context.Context, claimed Handoff) error {
	return s.q.MarkAgentHandoffDelivered(ctx, s.pool, sqlc.MarkAgentHandoffDeliveredParams{ID: eventID(claimed.ID), State: claimed.State,
		Lease: claimed.lease})
}

// RetryHandoffDelivery ends a failed delivery's lease early, at retryAt.
func (s *Store) RetryHandoffDelivery(ctx context.Context, claimed Handoff, retryAt time.Time) error {
	return s.q.RetryAgentHandoffDelivery(ctx, s.pool, sqlc.RetryAgentHandoffDeliveryParams{ID: eventID(claimed.ID), Lease: claimed.lease,
		RetryAt: eventTime(retryAt)})
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// checkContract checks a completion against the handoff's contract. The
// contract never changes after the offer, so this check before the row
// lock gives the same answer as one under it.
func checkContract(h Handoff, a HandoffAction) error {
	var errs []string
	if msg := agentcard.CheckResult(h.ResultSchema, a.Output); msg != "" {
		errs = append(errs, "result: "+msg)
	}
	for _, name := range h.RequiredArtifacts {
		if a.Files[name] == "" {
			errs = append(errs, fmt.Sprintf("files: %q is required; name an artifact you saved", name))
		}
	}
	for name := range a.Files {
		if !slices.Contains(h.RequiredArtifacts, name) {
			errs = append(errs, fmt.Sprintf("files: %q is not a required file; share other files with gregale_share_artifact", name))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	slices.Sort(errs)
	return &HandoffContractError{Errors: errs, ExpiresAt: h.ExpiresAt}
}

// handoffTx runs a transition. A completion that shares files takes the
// account's agent lock first, the same order as gregale_share_artifact.
func (s *Store) handoffTx(ctx context.Context, a HandoffAction, fn func(pgx.Tx) error) error {
	if a.State == HandoffCompleted && len(a.Files) > 0 {
		return s.locked(ctx, a.Actor.AccountID, fn)
	}
	return pgx.BeginFunc(ctx, s.pool, fn)
}

// shareHandoffFiles grants the sender read access to each required file in
// the completing transaction, while the handoff is still accepted. A file
// the receiver already shared on this handoff keeps its existing grant.
func (s *Store) shareHandoffFiles(ctx context.Context, tx pgx.Tx, h Handoff, a HandoffAction) error {
	o := a.Actor
	route, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
		ThreadID: o.ThreadID, IssuedAt: eventTime(o.IssuedAt)})
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(a.Files))
	for _, name := range names {
		in := ArtifactRequest{Owner: o.EventOwner, IssuedAt: o.IssuedAt, CallID: o.CallID, Operation: "get", ID: a.Files[name],
			HandoffID: h.ID, TTLSeconds: api.AgentArtifactShareMaxSeconds}
		files, err := s.readArtifacts(ctx, tx, in)
		if errors.Is(err, ErrNotFound) || err == nil && !files[0].Owned {
			return &HandoffContractError{Errors: []string{fmt.Sprintf("files: %q names no artifact this thread owns", name)}, ExpiresAt: h.ExpiresAt}
		}
		if err != nil {
			return err
		}
		// An A2A caller downloads files from the receiving account; its
		// sender thread is nominal and gets no grant (slice 5b-2).
		if h.A2AConsumer != "" {
			continue
		}
		if _, err := s.grantArtifact(ctx, tx, route, in, files[0]); err != nil && !errors.Is(err, ErrArtifactConflict) {
			return err
		}
	}
	return nil
}

// crossRoute is what a cross-account handoff records; zero for a handoff
// within the account.
type crossRoute struct {
	account, listing, allowance pgtype.UUID
	// remote is the outside A2A agent's allowance (slice 5c).
	remote     pgtype.UUID
	holds      []string
	skill      string
	priceCents int64
	// market holds the terms of a skill sold on the marketplace
	// (ADR-20261224104108). Its price is never in priceCents too.
	market *marketstore.Terms
}

// priceMillicents is what the handoff can cost its sender's mission.
func (c crossRoute) priceMillicents() int64 {
	if c.market != nil {
		return c.market.Price.Most("")
	}
	return c.priceCents * api.MillicentsPerCent
}

// MarketError tells an agent why the marketplace refused its handoff.
type MarketError struct{ Reason string }

func (e *MarketError) Error() string { return e.Reason }

func marketRefusal(err error) error {
	var limit *marketstore.LimitError
	switch {
	case errors.Is(err, marketstore.ErrSkillRequired):
		return ErrSkillRequired
	case errors.Is(err, marketstore.ErrNotFound):
		return &MarketError{"This skill is sold on the marketplace, and your organization has not enabled it or it takes no calls now. A person has to enable it."}
	case errors.Is(err, marketstore.ErrBalance):
		return &MarketError{"Your account's marketplace balance does not cover this handoff."}
	case errors.As(err, &limit):
		return &MarketError{fmt.Sprintf("This handoff would pass your organization's monthly limit for the service: %d of %d millicents are used and it needs %d.",
			limit.Used, limit.Limit, limit.Needed)}
	}
	return err
}

// handoffRoute resolves the receiving agent: an app of the sender's account
// and organization, or, with CrossAccount, another account's agent listed
// for the sender's account and allowed by the sender's organization.
func (s *Store) handoffRoute(ctx context.Context, tx pgx.Tx, in HandoffOffer, now time.Time) (sqlc.AgentHandoffRouteRow, crossRoute, error) {
	o := in.Sender
	if strings.HasPrefix(in.Agent, A2ARemotePrefix) {
		return s.a2aRemoteRoute(ctx, tx, in, now)
	}
	route, err := s.q.AgentHandoffRoute(ctx, tx, sqlc.AgentHandoffRouteParams{
		SenderEndpoint: eventID(o.EndpointID), AccountID: eventID(o.AccountID), Agent: in.Agent})
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return route, crossRoute{}, err
	}
	if !in.CrossAccount {
		return route, crossRoute{}, ErrNotFound
	}
	c, err := s.q.AgentCrossAccountRoute(ctx, tx, sqlc.AgentCrossAccountRouteParams{
		SenderEndpoint: eventID(o.EndpointID), AccountID: eventID(o.AccountID), Agent: in.Agent})
	if errors.Is(err, pgx.ErrNoRows) {
		return route, crossRoute{}, ErrNotFound
	}
	if err != nil {
		return route, crossRoute{}, err
	}
	if len(c.Skills) > 0 && !slices.Contains(c.Skills, in.Skill) {
		return route, crossRoute{}, fmt.Errorf("%w: name one of %v", ErrListingSkill, c.Skills)
	}
	open, err := s.q.CountOpenListingHandoffs(ctx, tx, sqlc.CountOpenListingHandoffsParams{ListingID: c.ListingID,
		AccountID: eventID(o.AccountID), AsOf: eventTime(now)})
	if err != nil {
		return route, crossRoute{}, err
	}
	if open >= c.MaxConcurrent {
		return route, crossRoute{}, &LimitError{Limit: "listing max_concurrent", Max: int(c.MaxConcurrent), Observed: int(open) + 1}
	}
	cr := crossRoute{account: c.RecipientAccount, listing: c.ListingID, allowance: c.AllowanceID, skill: in.Skill}
	if cr.market, err = s.market.HandoffTerms(ctx, tx, c.OrgID.String(), c.RecipientID.String(), in.Skill, now); err != nil {
		return route, crossRoute{}, marketRefusal(err)
	}
	if cr.market != nil && s.marketReleased != nil && (!s.marketReleased(ctx, o.AccountID) || !s.marketReleased(ctx, c.RecipientAccount.String())) {
		return route, crossRoute{}, marketRefusal(marketstore.ErrNotFound)
	}
	if cr.market == nil {
		if cr.priceCents, err = s.priceHandoff(ctx, tx, c.RecipientID, c.AllowanceID, in.Skill, now); err != nil {
			return route, crossRoute{}, err
		}
	}
	if c.Approval == ApprovalAlways || c.Approval == ApprovalFirst && !c.FirstApprovedAt.Valid {
		cr.holds = append(cr.holds, HoldCaller)
	}
	if c.ManualAccept {
		cr.holds = append(cr.holds, HoldReceiver)
	}
	route = sqlc.AgentHandoffRouteRow{SenderID: c.SenderID, SenderApp: c.SenderApp, OrgID: c.OrgID, RecipientID: c.RecipientID,
		RecipientEndpoint: c.RecipientEndpoint}
	return route, cr, nil
}

// recheckCrossAccount cancels an open cross-account handoff whose listing
// or allowance was revoked. The sender still reads the cancelled handoff;
// the receiver loses access, as it does while its inbox is paused.
func (s *Store) recheckCrossAccount(ctx context.Context, r sqlc.AgentHandoff, h Handoff, o EventOwner, now time.Time) (sqlc.AgentHandoff, Handoff, error) {
	sender := h.Sender.matches(o)
	for _, allowPaused := range []bool{true, false} {
		c, err := s.q.AgentCrossAccountRoute(ctx, s.pool, sqlc.AgentCrossAccountRouteParams{SenderEndpoint: r.SenderEndpoint,
			AccountID: r.AccountID, Agent: r.RecipientApp, AllowPaused: allowPaused})
		live := err == nil && c.SenderID == r.SenderAppID && c.RecipientID == r.RecipientAppID && c.RecipientEndpoint == r.RecipientEndpoint &&
			c.OrgID == r.OrgID && c.ListingID == r.ListingID && c.AllowanceID == r.AllowanceID && c.RecipientAccount == r.RecipientAccountID
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return r, h, err
		}
		switch {
		case live && (sender || !allowPaused):
			return r, h, nil
		case live:
			continue
		case !allowPaused:
			return r, h, ErrNotFound
		}
		if h.FinishedAt.IsZero() {
			cancelled, err := s.q.CancelRevokedAgentHandoff(ctx, s.pool, sqlc.CancelRevokedAgentHandoffParams{AsOf: eventTime(now), ID: r.ID})
			if err == nil {
				r, h = cancelled, handoffRow(cancelled)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return r, h, err
			}
		}
		if !sender {
			return r, h, ErrNotFound
		}
		return r, h, nil
	}
	return r, h, nil
}

// priceHandoff is the price of the named skill on the receiving agent's
// live card, reserved against the allowance's monthly limit under the
// allowance row lock (slice 3c). A card with any paid skill needs the
// skill named, so the caller always knows what it pays.
func (s *Store) priceHandoff(ctx context.Context, tx pgx.Tx, app, allowance pgtype.UUID, skill string, now time.Time) (int64, error) {
	prices, err := s.q.AgentLiveSkillPrices(ctx, tx, app)
	if err != nil {
		return 0, err
	}
	var price int64
	paid := false
	for _, p := range prices {
		paid = paid || p.PriceCents > 0
		if p.Skill == skill {
			price = p.PriceCents
		}
	}
	if paid && skill == "" {
		return 0, ErrSkillRequired
	}
	if price == 0 {
		return 0, nil
	}
	a, err := s.q.LockAgentAllowance(ctx, tx, allowance)
	if err != nil {
		return 0, err
	}
	spent, err := s.q.AgentAllowanceSpendCents(ctx, tx, sqlc.AgentAllowanceSpendCentsParams{AllowanceID: allowance,
		AsOf: eventTime(now), MonthStart: eventTime(monthStart(now))})
	if err != nil {
		return 0, err
	}
	if spent+price > a.MonthlyLimitCents {
		return 0, &AllowanceLimitError{LimitCents: a.MonthlyLimitCents, SpentCents: spent, PriceCents: price, Skill: skill}
	}
	return price, nil
}

// chargeHandoff records a completed paid handoff as a fixed-price line
// for the calling organization, an API consumer of the receiving app.
func (s *Store) chargeHandoff(ctx context.Context, tx pgx.Tx, r sqlc.AgentHandoff) error {
	if r.A2aConsumerID.Valid {
		return s.q.InsertAgentTaskCharge(ctx, tx, sqlc.InsertAgentTaskChargeParams{ConsumerID: r.A2aConsumerID, HandoffID: r.ID})
	}
	consumer, err := s.q.EnsureAgentCallerConsumer(ctx, tx, sqlc.EnsureAgentCallerConsumerParams{AppID: r.RecipientAppID, OrgID: r.OrgID})
	if err != nil {
		return err
	}
	return s.q.InsertAgentTaskCharge(ctx, tx, sqlc.InsertAgentTaskChargeParams{ConsumerID: consumer, HandoffID: r.ID})
}

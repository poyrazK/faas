package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// ADR-20261218143724 slice 5a: inbound A2A tasks. An A2A task is a handoff
// offered to a listed app by one of its API consumers. The record belongs to
// the receiving account; the sender columns name the consumer, so the
// receiving agent sees an ordinary handoff from "a2a".

var (
	// ErrA2AFileName is a file part named like one the task already has.
	ErrA2AFileName = errors.New("each file part of a task needs a distinct filename")
	// ErrA2ANotCancelable is CancelTask on a task that already ended.
	ErrA2ANotCancelable = errors.New("the task has already ended")
	// ErrA2AInputPending is a second question before the caller answered
	// the first; ErrA2ANoQuestion an answer to a task that asked nothing.
	ErrA2AInputPending = errors.New("the caller has not answered your last question yet")
	ErrA2ANoQuestion   = errors.New("the task is not waiting for input")
	// ErrNotA2A is gregale_request_input on an ordinary handoff.
	ErrNotA2A = errors.New("only A2A tasks can ask their caller for input; this handoff came from another agent")
)

// A2ACall is a task's sender_call: the A2A messageId, unique per consumer.
// The sender columns name the receiving app and endpoint, which they must
// reference, with thread "a2a".
func A2ACall(consumer, messageID string) string { return consumer + ":" + messageID }

// A2ACaller is who calls: a Gregale account (Account) or one of the app's
// API consumers (Consumer, from a consumer key).
type A2ACaller struct {
	Account, Consumer string
}

type A2AOffer struct {
	App                  string
	Caller               A2ACaller
	MessageID, ContextID string
	Request              []byte
	Lifetime             time.Duration
	Skill                string
	Contract             api.AgentSkillOutput
	// Files are the message's file parts by filename. The caller stores
	// each one's bytes, then calls FinishA2AFile (slice 5b-2).
	Files []string
	// Chain is what a Gregale caller's verified extension carried, or nil
	// (slice 5d). Missions reports whether the receiving account has
	// missions; the task then joins its context's inbound mission.
	Chain    *A2AChain
	Missions bool
}

// A2AFile is a file part of an A2A task, an artifact of the receiving
// account readable by the thread that accepted the task. Ready once its
// bytes are stored.
type A2AFile struct {
	ID, Name string
	Ready    bool
	api.AgentArtifactReceipt
}

// A2AConsumer resolves the caller to its consumer of the app. A Gregale
// account becomes one on its first task (create); reads never create it.
func (s *Store) A2AConsumer(ctx context.Context, app string, c A2ACaller, create bool) (string, error) {
	route, err := s.q.AgentA2ARoute(ctx, s.pool, sqlc.AgentA2ARouteParams{App: app, AllowPaused: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if c.Consumer != "" {
		ok, err := s.q.AgentA2AConsumerActive(ctx, s.pool, sqlc.AgentA2AConsumerActiveParams{ID: eventID(c.Consumer), AppID: route.RecipientID})
		if err != nil || !ok {
			return "", errors.Join(err, ErrNotFound)
		}
		return c.Consumer, nil
	}
	if !route.Public && !slices.Contains(route.Accounts, eventID(c.Account)) {
		return "", ErrNotFound
	}
	var id pgtype.UUID
	if create {
		id, err = s.q.EnsureAgentA2AAccountConsumer(ctx, s.pool, sqlc.EnsureAgentA2AAccountConsumerParams{AppID: route.RecipientID, CallerAccount: eventID(c.Account)})
	} else {
		id, err = s.q.AgentA2AAccountConsumer(ctx, s.pool, sqlc.AgentA2AAccountConsumerParams{AppID: route.RecipientID, CallerAccount: eventID(c.Account)})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return id.String(), err
}

// CreateA2ATask offers a task. Resending the same messageId returns the
// same task; a different message under that ID conflicts.
func (s *Store) CreateA2ATask(ctx context.Context, consumer string, in A2AOffer, now time.Time) (Handoff, error) {
	var out Handoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		route, err := s.q.AgentA2ARoute(ctx, tx, sqlc.AgentA2ARouteParams{App: in.App})
		if err != nil {
			return err
		}
		if err := s.q.LockAgentHandoffs(ctx, tx, route.RecipientAccount.String()); err != nil {
			return err
		}
		prior, err := s.q.AgentHandoffByCall(ctx, tx, sqlc.AgentHandoffByCallParams{SenderEndpoint: route.RecipientEndpoint, SenderThread: "a2a",
			SenderCall: A2ACall(consumer, in.MessageID)})
		if err == nil {
			if out, err = s.openHandoff(ctx, prior, handoffRow(prior)); err != nil {
				return err
			}
			if prior.RecipientAppID != route.RecipientID || prior.A2aContextID != in.ContextID || !bytes.Equal(out.Request, in.Request) {
				return ErrHandoffConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = s.insertA2ATask(ctx, tx, route, consumer, in, now)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if r := (*MissionRefusal)(nil); errors.As(err, &r) && r.mission.Valid {
		s.recordRefusal(ctx, r, now)
	}
	return out, err
}

func (s *Store) insertA2ATask(ctx context.Context, tx pgx.Tx, route sqlc.AgentA2ARouteRow, consumer string, in A2AOffer, now time.Time) (Handoff, error) {
	if len(route.Skills) > 0 && !slices.Contains(route.Skills, in.Skill) {
		return Handoff{}, ErrListingSkill
	}
	// An A2A caller is the app's own consumer and has no marketplace account
	// to charge, so it cannot take a sold skill for free.
	switch sold, err := s.market.HandoffTerms(ctx, tx, "", route.RecipientID.String(), in.Skill, now); {
	case errors.Is(err, marketstore.ErrSkillRequired):
		return Handoff{}, ErrSkillRequired
	case errors.Is(err, marketstore.ErrNotFound) || sold != nil:
		return Handoff{}, ErrSoldSkill
	case err != nil:
		return Handoff{}, err
	}
	if err := s.checkA2AChain(route, in.Chain); err != nil {
		return Handoff{}, err
	}
	open, err := s.q.CountOpenA2ATasks(ctx, tx, sqlc.CountOpenA2ATasksParams{ConsumerID: eventID(consumer), ListingID: route.ListingID, AsOf: eventTime(now)})
	if err != nil {
		return Handoff{}, err
	}
	if open >= route.MaxConcurrent {
		return Handoff{}, &LimitError{Limit: "listing max_concurrent", Max: int(route.MaxConcurrent), Observed: int(open) + 1}
	}
	count, err := s.q.CountAgentHandoffs(ctx, tx, sqlc.CountAgentHandoffsParams{AccountID: route.RecipientAccount, CreatedAt: eventTime(now.Add(-24 * time.Hour))})
	if err != nil {
		return Handoff{}, err
	}
	if count >= api.AgentHandoffsPerAccountPerDay {
		return Handoff{}, &LimitError{Limit: "AgentHandoffsPerAccountPerDay", Max: api.AgentHandoffsPerAccountPerDay, Observed: int(count)}
	}
	price, err := s.a2aPrice(ctx, tx, route.RecipientID, in.Skill)
	if err != nil {
		return Handoff{}, err
	}
	account := route.RecipientAccount.String()
	call := A2ACall(consumer, in.MessageID)
	request, err := s.payloads.Seal("handoff-request", in.Request, 1280, account, route.RecipientEndpoint.String(), "a2a", call)
	if err != nil {
		return Handoff{}, err
	}
	var caller pgtype.UUID
	if in.Caller.Consumer == "" {
		caller = eventID(in.Caller.Account)
	}
	var mission sqlc.AgentMission
	if in.Missions {
		if mission, err = s.a2aContextMission(ctx, tx, route, consumer, in, now); err != nil {
			return Handoff{}, err
		}
		depth := 1
		if in.Chain != nil {
			depth = in.Chain.Depth
		}
		if err := s.admitA2AMission(ctx, tx, mission, route, depth, now); err != nil {
			return Handoff{}, err
		}
	}
	// A listing with manual accept holds the task for the receiving
	// account's people (slice 5d); it stays submitted until released.
	holds := []string{}
	if route.ManualAccept {
		holds = append(holds, HoldReceiver)
	}
	chainDepth := int32(0)
	if in.Chain != nil {
		chainDepth = int32(in.Chain.Depth)
	}
	r, err := s.q.InsertAgentA2ATask(ctx, tx, sqlc.InsertAgentA2ATaskParams{AccountID: route.RecipientAccount, OrgID: route.OrgID,
		ConsumerID: eventID(consumer), Call: call, CreatedAt: eventTime(now), RecipientAppID: route.RecipientID,
		RecipientApp: route.RecipientApp, RecipientEndpoint: route.RecipientEndpoint, RequestBody: request,
		ExpiresAt: eventTime(now.Add(in.Lifetime)), ResultSchema: in.Contract.ResultSchema, ListingID: route.ListingID,
		Skill: in.Skill, PriceCents: price, CallerAccount: caller, ContextID: in.ContextID, RequiredArtifacts: nonNil(in.Contract.Publications),
		Holds: holds, A2aDepth: chainDepth, A2aAncestors: chainUUIDs(in.Chain)})
	if err != nil {
		return Handoff{}, err
	}
	if in.Missions {
		if err := s.joinA2AMission(ctx, tx, mission, r, in.Chain, now); err != nil {
			return Handoff{}, err
		}
	}
	if err := s.insertA2AFiles(ctx, tx, r, in.Files); err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// a2aPrice is the skill's price on the live card. An A2A caller is the
// app's own API consumer, so the charge goes on its statement without an
// allowance.
func (s *Store) a2aPrice(ctx context.Context, tx pgx.Tx, app pgtype.UUID, skill string) (int64, error) {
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
	return price, nil
}

// A2ATask reads one of the consumer's tasks.
func (s *Store) A2ATask(ctx context.Context, consumer, id string, now time.Time) (Handoff, error) {
	r, err := s.q.AgentA2ATask(ctx, s.pool, sqlc.AgentA2ATaskParams{ID: eventID(id), ConsumerID: eventID(consumer), Cutoff: eventTime(now.Add(-handoffRetention))})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.readA2A(ctx, r, true, now)
}

// readA2A rechecks the listing a task was made under, like
// recheckCrossAccount: a revoked listing or consumer cancels an open task;
// the caller still reads it and the receiver gets not-found.
func (s *Store) readA2A(ctx context.Context, r sqlc.AgentHandoff, caller bool, now time.Time) (Handoff, error) {
	h := handoffRow(r)
	route := func(allowPaused bool) (bool, error) {
		c, err := s.q.AgentA2ARoute(ctx, s.pool, sqlc.AgentA2ARouteParams{App: r.RecipientApp, AllowPaused: allowPaused})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil && c.RecipientID == r.RecipientAppID && c.RecipientEndpoint == r.RecipientEndpoint && c.ListingID == r.ListingID, err
	}
	live, err := route(true)
	if err != nil {
		return Handoff{}, err
	}
	if live {
		if live, err = s.q.AgentA2AConsumerActive(ctx, s.pool, sqlc.AgentA2AConsumerActiveParams{ID: r.A2aConsumerID, AppID: r.RecipientAppID}); err != nil {
			return Handoff{}, err
		}
	}
	// A paused inbox keeps the task but stops the receiver, as for any
	// handoff.
	if live && !caller {
		if ok, err := route(false); err != nil || !ok {
			return Handoff{}, errors.Join(err, ErrNotFound)
		}
	}
	if !live {
		if h.FinishedAt.IsZero() {
			cancelled, err := s.q.CancelRevokedAgentHandoff(ctx, s.pool, sqlc.CancelRevokedAgentHandoffParams{AsOf: eventTime(now), ID: r.ID})
			if err == nil {
				r, h = cancelled, handoffRow(cancelled)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return Handoff{}, err
			}
		}
		if !caller {
			return Handoff{}, ErrNotFound
		}
	}
	if h.FinishedAt.IsZero() && !now.Before(h.ExpiresAt) {
		h.State, h.FinishedAt = HandoffExpired, h.ExpiresAt
	}
	return s.openHandoff(ctx, r, h)
}

// ListA2ATasks pages the consumer's tasks with the app's agent, newest
// first. before is the last task of the previous page.
func (s *Store) ListA2ATasks(ctx context.Context, app, consumer, contextID string, before Handoff, size int32, now time.Time) ([]Handoff, error) {
	listings, err := s.q.AgentA2AListingIDs(ctx, s.pool, app)
	if err != nil {
		return nil, err
	}
	p := sqlc.ListAgentA2ATasksParams{ConsumerID: eventID(consumer), ListingIds: listings, ContextID: contextID,
		Cutoff: eventTime(now.Add(-handoffRetention)), PageSize: size}
	if before.ID != "" {
		p.BeforeCreated, p.BeforeID = eventTime(before.CreatedAt), eventID(before.ID)
	}
	rows, err := s.q.ListAgentA2ATasks(ctx, s.pool, p)
	if err != nil {
		return nil, err
	}
	out := make([]Handoff, 0, len(rows))
	for _, r := range rows {
		h, err := s.readA2A(ctx, r, true, now)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// CancelA2ATask cancels an open task. The receiving thread hears of it on
// the next delivery pass.
func (s *Store) CancelA2ATask(ctx context.Context, consumer, id string, now time.Time) (Handoff, error) {
	h, err := s.A2ATask(ctx, consumer, id, now)
	if err != nil {
		return Handoff{}, err
	}
	if !h.FinishedAt.IsZero() {
		if h.State == HandoffCancelled {
			return h, nil
		}
		return h, ErrA2ANotCancelable
	}
	r, err := s.q.CancelAgentA2ATask(ctx, s.pool, sqlc.CancelAgentA2ATaskParams{AsOf: eventTime(now), ID: eventID(id), ConsumerID: eventID(consumer)})
	if errors.Is(err, pgx.ErrNoRows) {
		if h, err = s.A2ATask(ctx, consumer, id, now); err == nil && h.State != HandoffCancelled {
			err = ErrA2ANotCancelable
		}
		return h, err
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// A2ACard is a listed app's live card as an A2A server sees it.
type A2ACard struct {
	Card             api.AgentCard
	DeploymentID     string
	AccountID, AppID string
	Public           bool
	ListingSkills    []string
	// OAuth is the listing's external issuer (slice 5a-2); zero if none.
	OAuth A2AOAuth
}

// A2AOAuth is a listing's external OAuth issuer.
type A2AOAuth struct {
	Issuer, Audience, JWKSURL string
}

// A2AAgentCard returns the card of an app listed for the caller: a public
// listing's for anyone (caller may be zero), a named one's only for those
// accounts or the app's own consumers.
func (s *Store) A2AAgentCard(ctx context.Context, app string, c A2ACaller) (A2ACard, error) {
	r, err := s.q.AgentA2ACard(ctx, s.pool, app)
	if errors.Is(err, pgx.ErrNoRows) {
		return A2ACard{}, ErrNotFound
	}
	if err != nil {
		return A2ACard{}, err
	}
	visible := r.Public || c.Consumer != "" || c.Account != "" && slices.Contains(r.Accounts, eventID(c.Account))
	if !visible {
		return A2ACard{}, ErrNotFound
	}
	out := A2ACard{DeploymentID: r.DeploymentID.String(), AccountID: r.AccountID.String(), AppID: r.AppID.String(), Public: r.Public,
		ListingSkills: r.ListingSkills, OAuth: A2AOAuth{Issuer: r.OauthIssuer, Audience: r.OauthAudience, JWKSURL: r.OauthJwksUrl}}
	if err := json.Unmarshal(r.Card, &out.Card); err != nil {
		return A2ACard{}, err
	}
	if len(out.ListingSkills) > 0 {
		out.Card.Skills = slices.DeleteFunc(out.Card.Skills, func(k api.AgentCardSkill) bool { return !slices.Contains(out.ListingSkills, k.ID) })
	}
	return out, nil
}

// RequestA2AInput records the receiving thread's question to the A2A
// caller (input-required, slice 5b). The task stays accepted; its caller
// sees TASK_STATE_INPUT_REQUIRED until it answers.
func (s *Store) RequestA2AInput(ctx context.Context, o EventOwner, id string, question []byte, now time.Time) (Handoff, error) {
	h, err := s.Handoff(ctx, o, id, now)
	if err != nil {
		return Handoff{}, err
	}
	switch {
	case h.A2AConsumer == "" || !h.Recipient.matches(o):
		return Handoff{}, ErrNotA2A
	case h.State != HandoffAccepted || !h.FinishedAt.IsZero():
		return Handoff{}, ErrHandoffConflict
	case h.InputTurns > h.Answered:
		return Handoff{}, ErrA2AInputPending
	case h.InputTurns >= api.AgentA2AInputTurns:
		return Handoff{}, &LimitError{Limit: "A2A input turns per task", Max: api.AgentA2AInputTurns, Observed: h.InputTurns + 1}
	}
	sealed, err := s.payloads.Seal("a2a-question", question, api.AgentHandoffBodyMaxBytes, h.Sender.AccountID, h.ID, strconv.Itoa(h.InputTurns+1))
	if err != nil {
		return Handoff{}, err
	}
	r, err := s.q.AskAgentA2AInput(ctx, s.pool, sqlc.AskAgentA2AInputParams{Question: sealed, ID: eventID(id), AsOf: eventTime(now), Turns: int32(h.InputTurns)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrHandoffConflict
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// AnswerA2ATask records the caller's answer to the pending question and
// schedules its delivery to the receiving thread. Retrying the same
// messageId returns the task unchanged.
func (s *Store) AnswerA2ATask(ctx context.Context, consumer, id, messageID string, answer []byte, files []string, now time.Time) (Handoff, error) {
	h, err := s.A2ATask(ctx, consumer, id, now)
	if err != nil {
		return Handoff{}, err
	}
	if h.Answered > 0 && h.AnswerMessage == messageID {
		return h, nil
	}
	if !h.FinishedAt.IsZero() || h.State != HandoffAccepted || h.Answered >= h.InputTurns {
		return h, ErrA2ANoQuestion
	}
	sealed, err := s.payloads.Seal("a2a-answer", answer, api.AgentHandoffBodyMaxBytes, h.Sender.AccountID, h.ID, strconv.Itoa(h.InputTurns))
	if err != nil {
		return Handoff{}, err
	}
	var r sqlc.AgentHandoff
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		r, err = s.q.AnswerAgentA2ATask(ctx, tx, sqlc.AnswerAgentA2ATaskParams{Answer: sealed, MessageID: messageID, AsOf: eventTime(now),
			ID: eventID(id), ConsumerID: eventID(consumer), Turns: int32(h.InputTurns)})
		if err != nil {
			return err
		}
		return s.insertA2AFiles(ctx, tx, r, files)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if h, err = s.A2ATask(ctx, consumer, id, now); err == nil && h.AnswerMessage != messageID {
			err = ErrA2ANoQuestion
		}
		return h, err
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}

// MarkA2AAnswerDelivered records that answer turn reached the receiving
// thread.
func (s *Store) MarkA2AAnswerDelivered(ctx context.Context, id string, turn int) error {
	return s.q.MarkAgentA2AAnswerDelivered(ctx, s.pool, sqlc.MarkAgentA2AAnswerDeliveredParams{ID: eventID(id), Turn: int32(turn)})
}

// insertA2AFiles records a message's file parts on its task: at most
// AgentA2AFilesPerTask per task, distinct names. They live as long as the
// task record and do not count against the account's file quota.
func (s *Store) insertA2AFiles(ctx context.Context, tx pgx.Tx, r sqlc.AgentHandoff, names []string) error {
	if len(names) == 0 {
		return nil
	}
	existing, err := s.q.ListAgentA2AFiles(ctx, tx, r.ID)
	if err != nil {
		return err
	}
	if n := len(existing) + len(names); n > api.AgentA2AFilesPerTask {
		return &LimitError{Limit: "AgentA2AFilesPerTask", Max: api.AgentA2AFilesPerTask, Observed: n}
	}
	seen := map[string]bool{}
	for _, f := range existing {
		seen[f.Name] = true
	}
	expires := r.ExpiresAt.Time.Add(handoffRetention)
	for _, name := range names {
		if seen[name] {
			return ErrA2AFileName
		}
		seen[name] = true
		if err := s.q.InsertAgentA2AFile(ctx, tx, sqlc.InsertAgentA2AFileParams{ID: eventID(uuid.NewString()), Name: name,
			ExpiresAt: eventTime(expires), HandoffID: r.ID}); err != nil {
			return err
		}
	}
	return nil
}

// A2AFiles lists a task's file parts.
func (s *Store) A2AFiles(ctx context.Context, taskID string) ([]A2AFile, error) {
	rows, err := s.q.ListAgentA2AFiles(ctx, s.pool, eventID(taskID))
	if err != nil {
		return nil, err
	}
	out := make([]A2AFile, 0, len(rows))
	for _, r := range rows {
		f := A2AFile{ID: r.ID.String(), Name: r.Name, Ready: r.CopyReceipt != nil}
		if f.Ready {
			if f.AgentArtifactReceipt, err = decodeArtifactReceipt(r.CopyReceipt); err != nil {
				return nil, err
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// FinishA2AFile marks a file part ready once its bytes are stored.
func (s *Store) FinishA2AFile(ctx context.Context, taskID, id string, receipt api.AgentArtifactReceipt) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return s.q.FinishAgentA2AFile(ctx, s.pool, sqlc.FinishAgentA2AFileParams{Receipt: raw, ID: eventID(id), HandoffID: eventID(taskID)})
}

// A2AResultFile is one file a completed task returned, read by its caller.
func (s *Store) A2AResultFile(ctx context.Context, consumer, taskID, name string, now time.Time) (account string, f Artifact, err error) {
	h, err := s.A2ATask(ctx, consumer, taskID, now)
	if err != nil {
		return "", Artifact{}, err
	}
	var out struct {
		Files map[string]string `json:"files"`
	}
	if h.State != HandoffCompleted || json.Unmarshal(h.Result, &out) != nil || out.Files[name] == "" {
		return "", Artifact{}, ErrNotFound
	}
	r, err := s.q.AgentA2AResultFile(ctx, s.pool, sqlc.AgentA2AResultFileParams{HandoffID: eventID(taskID), ID: eventID(out.Files[name])})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", Artifact{}, ErrNotFound
	}
	if err != nil {
		return "", Artifact{}, err
	}
	receipt, err := decodeArtifactReceipt(r.Receipt)
	if err != nil {
		return "", Artifact{}, err
	}
	return r.AccountID.String(), Artifact{AgentArtifactReceipt: receipt, ID: out.Files[name], Name: r.Name}, nil
}

// A2AOAuthIssuer returns the external OAuth issuer of the app's live
// listing and the app's ID; ErrNotFound when it has none.
func (s *Store) A2AOAuthIssuer(ctx context.Context, app string) (A2AOAuth, string, error) {
	r, err := s.q.AgentA2ACard(ctx, s.pool, app)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && r.OauthIssuer == "" {
		return A2AOAuth{}, "", ErrNotFound
	}
	if err != nil {
		return A2AOAuth{}, "", err
	}
	return A2AOAuth{Issuer: r.OauthIssuer, Audience: r.OauthAudience, JWKSURL: r.OauthJwksUrl}, r.AppID.String(), nil
}

// A2AOAuthConsumer returns the app's API consumer for a verified token
// subject of the listing's issuer, creating it on first sight. At most
// AgentA2AOAuthConsumersPerDay new ones per app a day. A revoked consumer
// is ErrNotFound.
func (s *Store) A2AOAuthConsumer(ctx context.Context, appID, issuer, subject string, now time.Time) (string, error) {
	if subject == "" || len(subject) > 255 || !utf8.ValidString(subject) {
		return "", ErrNotFound
	}
	sum := sha256.Sum256([]byte(issuer + "\n" + subject))
	ref := "oauth:" + hex.EncodeToString(sum[:])
	r, err := s.q.AgentA2AOAuthConsumer(ctx, s.pool, sqlc.AgentA2AOAuthConsumerParams{AppID: eventID(appID), ExternalRef: ref})
	if err == nil {
		if !r.Active {
			return "", ErrNotFound
		}
		return r.ID.String(), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	n, err := s.q.CountAgentA2AOAuthConsumers(ctx, s.pool, sqlc.CountAgentA2AOAuthConsumersParams{AppID: eventID(appID), Since: eventTime(now.Add(-24 * time.Hour))})
	if err != nil {
		return "", err
	}
	if n >= api.AgentA2AOAuthConsumersPerDay {
		return "", &LimitError{Limit: "AgentA2AOAuthConsumersPerDay", Max: api.AgentA2AOAuthConsumersPerDay, Observed: int(n) + 1}
	}
	name := "OAuth " + subject
	if utf8.RuneCountInString(name) > 128 {
		name = string([]rune(name)[:128])
	}
	created, err := s.q.InsertAgentA2AOAuthConsumer(ctx, s.pool, sqlc.InsertAgentA2AOAuthConsumerParams{ExternalRef: ref, Name: name, AppID: eventID(appID)})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !created.Active {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return created.ID.String(), nil
}

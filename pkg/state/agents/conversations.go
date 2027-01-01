package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Conversations (ADR-20261224213000): each user message is one agent run that
// continues the last one. Messages wait behind a running turn, and every run
// that ends saves the reply its harness left.

var (
	// ErrConversationNotFound means the account has no such open conversation.
	ErrConversationNotFound = errors.New("agents: conversation not found")
	// ErrConversationBusy means a message cannot be replaced while a turn runs
	// or a message waits.
	ErrConversationBusy = errors.New("agents: the conversation is working")
	// ErrMessageNotLast means a message cannot be replaced: another turn came
	// after it, or it is no user's message of the conversation.
	ErrMessageNotLast = errors.New("agents: not the conversation's last message")
	// ErrConversationFull means a conversation holds all the messages it can.
	ErrConversationFull = errors.New("agents: the conversation is full")
)

// Message roles.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Conversation is a series of runs of one agent version.
type Conversation struct {
	ID            string
	AgentID       string
	AgentName     string
	AgentActive   bool
	AgentVersion  int
	TenantID      string
	Inputs        json.RawMessage
	Checkout      *Checkout
	Untrusted     bool
	Messages      int    // sent and saved so far
	RunID         string // the running turn's run; empty when idle
	WaitsApproval bool   // the running turn holds a call for a decision
	Queued        int    // messages waiting for their turn
	CreatedAt     time.Time
	LastMessageAt time.Time // zero before the first message
	ExpiresAt     time.Time

	// CustomerStarted: the tenant holds the conversation itself, and nobody
	// else sends messages. CustomerFilesID is the upload it sent along.
	CustomerStarted bool
	CustomerFilesID string
	// Title is what the agent's customers read, or its name.
	Title string
	// OfferRevision is the offer the conversation was opened under when that
	// charges it once: its price and MessagesMax hold until it ends. It is 0
	// when each message is charged.
	OfferRevision int
	MessagesMax   int
	// MessagesSent are the user messages that got a run or still may.
	MessagesSent int
	// PersonOn: a person of the seller's may take the conversation over, and
	// InboxStaffed: somebody reads the inbox. Person is the newest takeover.
	PersonOn     bool
	InboxStaffed bool
	Person       Takeover
	// BudgetMillicents is what the model calls of all turns may cost
	// together, 0 for no limit, and SpentMillicents what they have cost.
	BudgetMillicents int64
	SpentMillicents  int64

	// lastTurn is what the newest turn could spend and did, and whether its
	// last model call was refused for that.
	lastTurn struct {
		exhausted     bool
		budget, spent int64
	}
	lastRunID string
	// savingFiles: the last turn has ended, and agentd still stores its files
	// for the next one.
	savingFiles bool
	// versionFixed: neither the app's release nor a rollout chose the version.
	versionFixed bool
}

// Message is one user message or saved reply. A user message with neither
// a run nor an error waits for its turn.
type Message struct {
	Seq            int64
	Role           string
	Author         string // the person who wrote it, for RolePerson
	Content        string
	Truncated      bool
	RunID          string
	RunState       string
	ErrorCode      string // why a user message got no run
	OutcomeCode    string
	OutcomeMessage string
	ReplyTo        int64 // the message a reply answers
	// Replaces is the first of the user's messages that this one took the
	// place of, together with the replies to them. 0: none.
	Replaces int64
	Question *api.AgentConversationQuestion
	// Files are what the user sent, or the reply's output files.
	Files     []OutputFile
	CreatedAt time.Time
}

// State is the message's state as the API names it.
func (m Message) State() string {
	switch {
	case m.Role == RolePerson || m.ErrorCode == errorToPerson:
		return api.AgentMessageDone
	case m.ErrorCode == StateCancelled || m.RunState == StateCancelled:
		return api.AgentMessageCancelled
	case m.ErrorCode != "":
		return api.AgentMessageFailed
	case m.RunID == "":
		return api.AgentMessageQueued
	case m.RunState == StateSucceeded:
		return api.AgentMessageDone
	case Run{State: m.RunState}.Terminal():
		return api.AgentMessageFailed
	}
	return api.AgentMessageWorking
}

// Reply is what a run's harness answered.
type Reply struct {
	Text      string
	Truncated bool
	// Question, when set, replaces the one the run asked with
	// api.AgentCapabilityAskUser.
	Question *api.AgentConversationQuestion
}

// NewConversation is a conversation to start, with its first message or
// without one.
type NewConversation struct {
	AccountID string
	Agent     string
	Version   int // 0: the version a run without one would get
	TenantID  string
	DedupeKey string
	Inputs    json.RawMessage
	Checkout  *Checkout
	Untrusted bool
	// BudgetMillicents limits what all turns' model calls cost; 0: no limit.
	BudgetMillicents int64
	Message          *NewMessage
	Limits           ConversationLimits
	// Customer is set when the tenant opens the conversation itself.
	Customer *CustomerChat
}

// NewMessage is a user message to add.
type NewMessage struct {
	Content   string
	DedupeKey string
	// Files are the IDs of uploaded files to send along.
	Files []string
	// Replaces is the seq of the last message when this one takes its place,
	// and that of its reply. Without Content it says the same again, and with
	// nil Files it keeps the files.
	Replaces int64
	// TokenID is the browser token it was sent with. Such a message is
	// untrusted, and counts against the token.
	TokenID string
	// TenantID is set when the tenant sends it to a conversation of its own.
	TenantID string
}

// ConversationLimits are the plan's limits a conversation is checked against.
type ConversationLimits struct {
	Open int
	Runs AdmitLimits
}

// ConversationPlanLimits are plan's limits.
func ConversationPlanLimits(plan api.Plan) ConversationLimits {
	return ConversationLimits{Open: api.AgentConversationsPerAccount[plan.PlanIndex()], Runs: PlanLimits(plan)}
}

// ConversationFilter narrows a listing. Before pages backwards.
type ConversationFilter struct {
	Agent    string
	TenantID string
	// CustomerOnly keeps the conversations tenants hold themselves.
	CustomerOnly bool
	Before       *Conversation
	Limit        int
}

// StartConversation opens a conversation, or returns the open one that
// already holds the dedupe key (existing is then true). A first message that
// cannot be admitted opens nothing.
func (s *Store) StartConversation(ctx context.Context, n NewConversation) (c Conversation, existing bool, err error) {
	err = s.locked(ctx, n.AccountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, n.AccountID, n.Agent)
		if err != nil {
			return err
		}
		id := ""
		if n.DedupeKey != "" {
			id, err = s.q.FindDedupedAgentConversation(ctx, tx, sqlc.FindDedupedAgentConversationParams{AgentID: agent.ID,
				TenantID: optText(n.TenantID), DedupeKey: n.DedupeKey})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("find deduped conversation: %w", err)
			}
			existing = err == nil
		}
		if !existing {
			if id, err = s.insertConversation(ctx, tx, n, agent); err != nil {
				return err
			}
			if err := s.giveVisitor(ctx, tx, n, id); err != nil {
				return err
			}
			if n.Message != nil {
				if _, _, err := s.send(ctx, tx, n.AccountID, id, *n.Message, n.Limits); err != nil {
					return err
				}
			}
		}
		c, err = s.conversation(ctx, tx, n.AccountID, id)
		return err
	})
	if err != nil {
		return Conversation{}, false, err
	}
	return c, existing, nil
}

func (s *Store) insertConversation(ctx context.Context, tx pgx.Tx, n NewConversation, agent Agent) (string, error) {
	if err := s.checkTenant(ctx, tx, n.AccountID, n.TenantID); err != nil {
		return "", err
	}
	open, err := s.q.CountOpenAgentConversations(ctx, tx, n.AccountID)
	if err != nil {
		return "", fmt.Errorf("count conversations: %w", err)
	}
	if int(open) >= n.Limits.Open {
		return "", &LimitError{Limit: "AgentConversationsPerAccount", Max: n.Limits.Open, Observed: int(open)}
	}
	if n.Customer != nil {
		if err := s.checkCustomerChat(ctx, tx, n, agent); err != nil {
			return "", err
		}
	}
	version, fixed, err := s.conversationVersion(ctx, tx, n, agent)
	if err != nil {
		return "", err
	}
	inputs := n.Inputs
	if len(inputs) == 0 {
		inputs = json.RawMessage(`{}`)
	}
	params := sqlc.InsertAgentConversationParams{AccountID: n.AccountID, AgentID: agent.ID, AgentVersion: int32(version.Version),
		TenantID: optText(n.TenantID), DedupeKey: optText(n.DedupeKey), Inputs: inputs, InputUntrusted: n.Untrusted, VersionFixed: fixed,
		AiBudgetMillicents: optInt8(n.BudgetMillicents), RetentionDays: api.AgentConversationRetentionDays}
	if n.Customer != nil {
		params.CustomerStarted, params.CustomerFilesID = true, optText(n.Customer.FilesID)
	}
	if n.Checkout != nil {
		checkout, err := s.resolveCheckout(ctx, tx, n.AccountID, *n.Checkout)
		if err != nil {
			return "", err
		}
		params.CheckoutRepository, params.CheckoutCommit = optText(checkout.Repository), optText(checkout.Commit)
		params.CheckoutInstallationID = optInt8(checkout.InstallationID)
	}
	if n.TenantID != "" {
		offer, active, err := s.offer(ctx, tx, n.AccountID, agent.ID)
		if err != nil && !errors.Is(err, ErrOfferNotFound) {
			return "", err
		}
		if active && offer.ChatPricing == api.AgentChatPerConversation {
			params.OfferRevision = optInt(offer.Revision)
		}
	}
	id, err := s.q.InsertAgentConversation(ctx, tx, params)
	if err != nil {
		return "", fmt.Errorf("insert conversation: %w", err)
	}
	return id, nil
}

// conversationVersion is the version every turn of a new conversation runs,
// and whether something else than the agent's release chose it. While a
// version rolls out, a conversation counts as one run of it, and gets the
// other version when the chosen one refuses it, as a run does (admitChosen).
func (s *Store) conversationVersion(ctx context.Context, tx pgx.Tx, n NewConversation, agent Agent) (Version, bool, error) {
	a := Admission{AccountID: n.AccountID, Version: n.Version, TenantID: n.TenantID, Limits: n.Limits.Runs}
	var offer Offer
	choice := versionChoice{number: n.Version, fixed: true}
	if n.Version == 0 {
		var err error
		if offer, choice, err = s.admissionOffer(ctx, tx, a, agent); err != nil {
			return Version{}, false, err
		}
	}
	check := func(number int) (Version, error) {
		version, err := s.version(ctx, tx, n.AccountID, agent.ID, number)
		if err != nil {
			return Version{}, err
		}
		// A conversation names no issue or pull request to comment on.
		if err := s.resolveDeliveryTargets(ctx, tx, &Admission{AccountID: n.AccountID}, version); err != nil || choice.other == 0 {
			return version, err
		}
		// Between two versions, what the first turn would be refused for
		// matters now: later the conversation keeps the one it has.
		if err := s.checkAdmission(ctx, tx, a, version, nil); err != nil || offer.Revision == 0 {
			return version, err
		}
		return version, s.checkOffer(ctx, tx, a, offer, version)
	}
	version, err := check(choice.number)
	if err == nil || choice.other == 0 {
		return version, choice.fixed, err
	}
	version, otherErr := check(choice.other)
	if otherErr != nil {
		return Version{}, false, err
	}
	if err := s.q.MoveAgentRolloutRun(ctx, tx, sqlc.MoveAgentRolloutRunParams{Version: int32(choice.other), AgentID: agent.ID}); err != nil {
		return Version{}, false, fmt.Errorf("move rollout run: %w", err)
	}
	return version, choice.fixed, nil
}

// SendMessage adds a user message, and starts its turn when none is running
// or waiting. existing means the dedupe key was used before: the earlier
// message is returned and nothing is added.
func (s *Store) SendMessage(ctx context.Context, accountID, conversationID string, m NewMessage, limits ConversationLimits) (msg Message, existing bool, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		var seq int64
		if seq, existing, err = s.send(ctx, tx, accountID, conversationID, m, limits); err != nil {
			return err
		}
		msg, err = s.message(ctx, tx, conversationID, seq)
		return err
	})
	if err != nil {
		return Message{}, false, err
	}
	return msg, existing, nil
}

// send runs under the account's lock.
func (s *Store) send(ctx context.Context, tx pgx.Tx, accountID, conversationID string, m NewMessage, limits ConversationLimits) (seq int64, existing bool, err error) {
	c, err := s.conversation(ctx, tx, accountID, conversationID)
	if err != nil {
		return 0, false, err
	}
	if m.TenantID != "" && (!c.CustomerStarted || c.TenantID != m.TenantID) {
		return 0, false, ErrConversationNotFound
	}
	if m.TenantID == "" && c.CustomerStarted {
		return 0, false, ErrCustomerConversation
	}
	if m.DedupeKey != "" {
		seq, err := s.q.FindDedupedAgentConversationMessage(ctx, tx, sqlc.FindDedupedAgentConversationMessageParams{
			ConversationID: c.ID, DedupeKey: m.DedupeKey})
		if err == nil {
			return seq, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, fmt.Errorf("find deduped message: %w", err)
		}
	}
	if seq, ok, err := s.sendToPerson(ctx, tx, accountID, c, m); err != nil || ok {
		return seq, false, err
	}
	var last replacedMessage
	if m.Replaces != 0 {
		if last, err = s.replaceable(ctx, tx, c, &m); err != nil {
			return 0, false, err
		}
	}
	if c.Queued >= api.AgentConversationQueuedMax {
		return 0, false, &LimitError{Limit: "AgentConversationQueuedMax", Max: api.AgentConversationQueuedMax, Observed: c.Queued}
	}
	// Room for this message, for the replies still to come and for its own.
	pending := c.Queued
	if c.RunID != "" {
		pending++
	}
	if c.Messages+pending+2 > api.AgentConversationMessagesMax || (c.OfferRevision != 0 && c.MessagesSent >= c.MessagesMax) {
		return 0, false, ErrConversationFull
	}
	if c.budgetSpent() {
		return 0, false, ErrConversationBudget
	}
	retentionDays, err := s.checkVisitorMessage(ctx, tx, accountID, c)
	if err != nil {
		return 0, false, err
	}
	if m.TokenID != "" {
		if err := s.useToken(ctx, tx, c.ID, m.TokenID); err != nil {
			return 0, false, err
		}
	}
	if err := s.q.ExtendConversationWorkspaces(ctx, tx, sqlc.ExtendConversationWorkspacesParams{ConversationID: c.ID,
		RetentionDays: retentionDays}); err != nil {
		return 0, false, fmt.Errorf("extend conversation workspaces: %w", err)
	}
	if seq, err = s.q.TakeAgentConversationSeq(ctx, tx, sqlc.TakeAgentConversationSeqParams{ConversationID: c.ID,
		RetentionDays: retentionDays}); err != nil {
		return 0, false, fmt.Errorf("number message: %w", err)
	}
	params := sqlc.InsertAgentConversationMessageParams{ConversationID: c.ID, Seq: seq, Content: m.Content, DedupeKey: optText(m.DedupeKey),
		Untrusted: m.TokenID != "" || last.untrusted}
	if m.Replaces != 0 {
		if params.Replaces, err = s.replace(ctx, tx, c, m, seq, last); err != nil {
			return 0, false, err
		}
		if c, err = s.conversation(ctx, tx, accountID, c.ID); err != nil { // its last turn is another now
			return 0, false, err
		}
	}
	if err := s.q.InsertAgentConversationMessage(ctx, tx, params); err != nil {
		return 0, false, fmt.Errorf("insert message: %w", err)
	}
	if err := s.attachFiles(ctx, tx, c.ID, seq, m.Files); err != nil {
		return 0, false, err
	}
	if err := s.q.NotifyAgentConversationChanged(ctx, tx, c.ID); err != nil {
		return 0, false, fmt.Errorf("announce message: %w", err)
	}
	if c.RunID != "" || c.Queued > 0 || c.savingFiles {
		return seq, false, nil
	}
	return seq, false, s.startTurn(ctx, tx, accountID, c, turn{seq: seq, content: m.Content, untrusted: params.Untrusted || len(m.Files) > 0 || last.files}, limits.Runs)
}

// turn is the message a run answers.
type turn struct {
	seq       int64
	content   string
	untrusted bool
}

// startTurn admits the run of a message; the conversation has none running.
func (s *Store) startTurn(ctx context.Context, tx pgx.Tx, accountID string, c Conversation, t turn, limits AdmitLimits) error {
	if !c.AgentActive {
		return ErrNotFound
	}
	if c.budgetSpent() {
		return ErrConversationBudget
	}
	version, err := s.version(ctx, tx, accountID, c.AgentID, c.AgentVersion)
	if err != nil {
		return err
	}
	a := Admission{AccountID: accountID, Version: version.Version, Trigger: "api", Conversation: true, TenantID: c.TenantID, Inputs: c.Inputs, Checkout: c.Checkout,
		InputUntrusted: c.Untrusted || t.untrusted, Limits: limits,
		// A turn is one run: its reply and workspace carry the conversation on.
		Fanout: &api.AgentFanout{Count: 1},
		// Only the first turn is a run the rollout gave the version.
		versionFixed: c.versionFixed || t.seq > 1}
	if c.CustomerStarted {
		a.Customer = &CustomerStart{FilesID: c.CustomerFilesID, Chat: true, LaterTurn: t.seq > 1}
	}
	// Every turn starts as tainted as the last one ended, also when it gets
	// only the transcript (ADR-20261224213000 §7).
	if c.lastRunID != "" {
		last, err := s.continued(ctx, tx, accountID, c.AgentID, c.lastRunID)
		if err != nil {
			return err
		}
		a.InputUntrusted = a.InputUntrusted || last.tainted
	}
	known, err := s.continueTurn(ctx, tx, c, version, &a)
	if err != nil {
		return err
	}
	prompt, err := s.turnPrompt(ctx, tx, c.ID, known, t.content)
	if err != nil {
		return err
	}
	a.Prompt = &prompt
	// A tenant's turn is charged like any run for it (ADR-20261222164500).
	offer, _, err := s.admissionOffer(ctx, tx, a, Agent{ID: c.AgentID})
	if err != nil {
		return err
	}
	if offer.Revision != 0 && c.OfferRevision != 0 {
		if offer, err = s.conversationOffer(ctx, tx, c, accountID, offer, &a); err != nil {
			return err
		}
	}
	runID, err := s.admitVersion(ctx, tx, a, c.AgentID, version.Version, offer)
	if err != nil {
		return err
	}
	n, err := s.q.StartAgentConversationMessage(ctx, tx, sqlc.StartAgentConversationMessageParams{RunID: runID, ConversationID: c.ID, Seq: t.seq})
	if err != nil {
		return fmt.Errorf("start message: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("agents: message %d of conversation %s has started already", t.seq, c.ID)
	}
	return nil
}

// conversationOffer is the offer a conversation charged once was opened
// under, and tells the admission what the conversation has paid. Whether
// customers may still start the agent is for the current offer to say.
func (s *Store) conversationOffer(ctx context.Context, tx pgx.Tx, c Conversation, accountID string, current Offer, a *Admission) (Offer, error) {
	offer, _, err := s.offerAt(ctx, tx, accountID, c.AgentID, c.OfferRevision)
	if err != nil {
		return Offer{}, err
	}
	offer.CustomerStart, offer.Chat = current.CustomerStart, current.Chat
	a.paidConversation = c.ID
	if a.conversationPaid, err = s.q.AgentConversationPaid(ctx, tx, c.ID); err != nil {
		return Offer{}, fmt.Errorf("read what the conversation paid: %w", err)
	}
	return offer, nil
}

// continueTurn makes a continue the newest turn whose workspace is kept. It
// returns the last message the harness's resumed session holds: 0 when it
// resumes none.
func (s *Store) continueTurn(ctx context.Context, tx pgx.Tx, c Conversation, version Version, a *Admission) (int64, error) {
	row, err := s.q.AgentConversationWorkspaceRun(ctx, tx, c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the conversation's workspace: %w", err)
	}
	a.ContinueFrom = row.RunID
	if row.HasSession && int(row.AgentVersion) == version.Version && resumesSession(version.Harness) {
		return row.Seq, nil
	}
	return 0, nil
}

// resumesSession reports whether agentd starts the harness with its resume
// command: only a preset's own command has one.
func resumesSession(h Harness) bool {
	preset, ok := agentpresets.Lookup(h.Preset)
	return ok && len(preset.Continue) > 0 && (len(h.Run) == 0 || slices.Equal(h.Run, preset.Run))
}

const historyIntro = "Earlier messages of this conversation that you may not have seen, oldest first, one JSON object per line:\n"

// turnPrompt puts the messages after known, which the harness does not hold,
// in front of the new one. JSON keeps a message from passing for another.
func (s *Store) turnPrompt(ctx context.Context, tx pgx.Tx, conversationID string, known int64, content string) (string, error) {
	rows, err := s.q.AgentConversationHistory(ctx, tx, sqlc.AgentConversationHistoryParams{ConversationID: conversationID,
		AfterSeq: known, MaxRows: api.AgentConversationMessagesMax})
	if err != nil {
		return "", fmt.Errorf("read conversation history: %w", err)
	}
	history := historyLines(rows)
	if history == "" {
		return content, nil
	}
	return historyIntro + history + "\nThe new message to answer:\n" + content, nil
}

// historyLines renders rows, which come newest first, oldest first: as many
// of the newest as api.AgentConversationHistoryMaxBytes holds.
func historyLines(rows []sqlc.AgentConversationHistoryRow) string {
	var lines []string
	left := api.AgentConversationHistoryMaxBytes
	for _, r := range rows {
		content := withQuestion(r.Content, r.Question)
		if content == "" {
			continue
		}
		line, err := json.Marshal(map[string]string{"role": r.Role, "content": content})
		if err != nil { // strings always encode
			continue
		}
		if left -= len(line) + 1; left < 0 {
			break
		}
		lines = append(lines, string(line)+"\n")
	}
	slices.Reverse(lines)
	return strings.Join(lines, "")
}

// withQuestion is a message as the agent gets it back: with what it asked.
func withQuestion(content string, raw []byte) string {
	q := questionFrom(raw)
	if q == nil {
		return content
	}
	content = strings.TrimSpace(content + "\n\n" + q.Text)
	for _, choice := range q.Choices {
		content += "\n- " + choice
	}
	return content
}

// questionFrom reads a stored question; nil when there is none.
func questionFrom(raw []byte) *api.AgentConversationQuestion {
	var q api.AgentConversationQuestion
	if len(raw) == 0 || json.Unmarshal(raw, &q) != nil || q.Text == "" {
		return nil
	}
	return &q
}

// Conversation reads an open conversation.
func (s *Store) Conversation(ctx context.Context, accountID, id string) (Conversation, error) {
	return s.conversation(ctx, s.pool, accountID, id)
}

func (s *Store) conversation(ctx context.Context, db sqlc.DBTX, accountID, id string) (Conversation, error) {
	if !isUUID(id) {
		return Conversation{}, ErrConversationNotFound
	}
	row, err := s.q.GetAgentConversation(ctx, db, sqlc.GetAgentConversationParams{ConversationID: id, AccountID: accountID,
		SavingSeconds: api.AgentConversationFilesSaveSec})
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, ErrConversationNotFound
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("read conversation: %w", err)
	}
	return conversationFrom(row), nil
}

func conversationFrom(row sqlc.GetAgentConversationRow) Conversation {
	c := Conversation{ID: row.ID, AgentID: row.AgentID, AgentName: row.AgentName, AgentActive: row.AgentState == "active",
		AgentVersion: int(row.AgentVersion), TenantID: row.TenantID, Inputs: row.Inputs, Untrusted: row.InputUntrusted,
		Checkout: checkoutFrom(row.CheckoutRepository, row.CheckoutCommit, row.CheckoutInstallationID),
		Messages: int(row.NextSeq - 1), Queued: int(row.Queued), CreatedAt: row.CreatedAt.Time, LastMessageAt: row.LastMessageAt.Time,
		ExpiresAt: row.ExpiresAt.Time, CustomerStarted: row.CustomerStarted, CustomerFilesID: row.CustomerFilesID, Title: row.Title,
		OfferRevision: int(row.OfferRevision), MessagesMax: int(row.MessagesMax), MessagesSent: int(row.MessagesSent), lastRunID: row.LastRunID, savingFiles: row.SavingFiles, versionFixed: row.VersionFixed,
		BudgetMillicents: row.AiBudgetMillicents, SpentMillicents: row.AiSpentMillicents}
	c.PersonOn, c.InboxStaffed = row.PersonOn, row.InboxStaffed
	c.Person = Takeover{State: row.PersonState, AskedBy: row.PersonAskedBy, Name: row.PersonName, Email: row.PersonEmail, EndedBy: row.PersonEndedBy, AskedAt: row.PersonAskedAt.Time}
	c.lastTurn.exhausted, c.lastTurn.budget, c.lastTurn.spent = row.LastTurnExhausted, row.LastTurnBudgetMillicents, row.LastTurnSpentMillicents
	if row.LastRunID != "" && !terminalState(row.LastRunState) {
		c.RunID, c.WaitsApproval = row.LastRunID, row.WaitsApproval
	}
	return c
}

// Conversations lists open conversations, newest first.
func (s *Store) Conversations(ctx context.Context, accountID string, f ConversationFilter) ([]Conversation, error) {
	params := sqlc.ListAgentConversationsParams{AccountID: accountID, TenantID: optText(f.TenantID), CustomerOnly: f.CustomerOnly, MaxRows: int32(f.Limit),
		SavingSeconds: api.AgentConversationFilesSaveSec}
	if f.TenantID != "" && !isUUID(f.TenantID) {
		return []Conversation{}, nil
	}
	if f.Agent != "" {
		agent, err := s.activeAgent(ctx, s.pool, accountID, f.Agent)
		if errors.Is(err, ErrNotFound) {
			return []Conversation{}, nil
		}
		if err != nil {
			return nil, err
		}
		params.AgentID = optText(agent.ID)
	}
	if f.Before != nil {
		params.BeforeCreatedAt = pgtype.Timestamptz{Time: f.Before.CreatedAt, Valid: true}
		params.BeforeID = optText(f.Before.ID)
	}
	rows, err := s.q.ListAgentConversations(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	out := make([]Conversation, 0, len(rows))
	for _, row := range rows {
		out = append(out, conversationFrom(sqlc.GetAgentConversationRow(row)))
	}
	return out, nil
}

// ConversationMessages lists up to limit messages after a message, oldest
// first.
func (s *Store) ConversationMessages(ctx context.Context, accountID, id string, after int64, limit int) ([]Message, error) {
	c, err := s.conversation(ctx, s.pool, accountID, id)
	if err != nil {
		return nil, err
	}
	return s.messages(ctx, s.pool, sqlc.ListAgentConversationMessagesParams{ConversationID: c.ID, AfterSeq: after, MaxRows: int32(limit)})
}

// message reads one message, also one that was replaced.
func (s *Store) message(ctx context.Context, db sqlc.DBTX, id string, seq int64) (Message, error) {
	found, err := s.messages(ctx, db, sqlc.ListAgentConversationMessagesParams{ConversationID: id, AfterSeq: seq - 1, MaxRows: 1, WithReplaced: true})
	if err != nil {
		return Message{}, err
	}
	if len(found) != 1 || found[0].Seq != seq {
		return Message{}, fmt.Errorf("agents: conversation %s has no message %d", id, seq)
	}
	return found[0], nil
}

func (s *Store) messages(ctx context.Context, db sqlc.DBTX, params sqlc.ListAgentConversationMessagesParams) ([]Message, error) {
	rows, err := s.q.ListAgentConversationMessages(ctx, db, params)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	out := make([]Message, 0, len(rows))
	for _, r := range rows {
		files, err := messageFiles(r.Files)
		if err != nil {
			return nil, err
		}
		out = append(out, Message{Seq: r.Seq, Role: r.Role, Author: r.Author, Content: r.Content, Truncated: r.Truncated, RunID: r.RunID, RunState: r.RunState,
			ErrorCode: r.ErrorCode, OutcomeCode: r.OutcomeCode, OutcomeMessage: r.OutcomeMessage, ReplyTo: r.ReplyTo, Replaces: r.Replaces, CreatedAt: r.CreatedAt.Time,
			Question: questionFrom(r.Question), Files: files})
	}
	return out, nil
}

// StopConversation cancels the running turn and the messages waiting behind
// it. The conversation goes on with the next message.
func (s *Store) StopConversation(ctx context.Context, accountID, id string) (Conversation, error) {
	var out Conversation
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		cancelled, err := s.stopTurns(ctx, tx, accountID, c)
		if err != nil {
			return err
		}
		for _, seq := range cancelled {
			if err := s.announceUnanswered(ctx, tx, accountID, c, seq); err != nil {
				return err
			}
		}
		out, err = s.conversation(ctx, tx, accountID, id)
		return err
	})
	return out, err
}

// stopTurns returns the waiting messages it cancelled.
func (s *Store) stopTurns(ctx context.Context, tx pgx.Tx, accountID string, c Conversation) ([]int64, error) {
	if c.RunID != "" {
		// The run may have ended since it was read.
		if err := s.cancelRun(ctx, tx, accountID, c.RunID); err != nil && !errors.Is(err, errNoTransition) {
			return nil, err
		}
	}
	cancelled, err := s.q.FailWaitingAgentConversationMessages(ctx, tx, sqlc.FailWaitingAgentConversationMessagesParams{ErrorCode: StateCancelled,
		ConversationID: c.ID})
	if err != nil {
		return nil, fmt.Errorf("cancel waiting messages: %w", err)
	}
	return cancelled, nil
}

// DeleteConversation stops a conversation and hides it. agentd removes its
// content once the last run has ended.
func (s *Store) DeleteConversation(ctx context.Context, accountID, id string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		// Marked first: a deleted conversation's turns are not announced.
		if _, err := s.q.MarkAgentConversationDeleted(ctx, tx, sqlc.MarkAgentConversationDeletedParams{ConversationID: id, AccountID: accountID}); err != nil {
			return fmt.Errorf("delete conversation: %w", err)
		}
		if _, err = s.stopTurns(ctx, tx, accountID, c); err != nil {
			return err
		}
		// A webhook that waits for its next try must not send now what was
		// said; agentd removes the rest later.
		if err := s.q.EraseAgentConversationRunWebhooks(ctx, tx, c.ID); err != nil {
			return fmt.Errorf("erase the runs' webhooks: %w", err)
		}
		if err := s.q.EraseAgentConversationWebhookDeliveries(ctx, tx, c.ID); err != nil {
			return fmt.Errorf("erase the conversation's webhooks: %w", err)
		}
		return nil
	})
}

// saveReply records what a conversation's run answered, in the transaction
// that ends the run; the first call for a run wins, and a run outside a
// conversation has none. Call it once the run's own row is updated.
func (s *Store) saveReply(ctx context.Context, tx pgx.Tx, runID string, r Reply) error {
	params := sqlc.InsertAgentConversationReplyParams{RunID: runID, Content: r.Text, Truncated: r.Truncated}
	if r.Question != nil {
		var err error
		if params.Question, err = json.Marshal(r.Question); err != nil {
			return fmt.Errorf("encode conversation question: %w", err)
		}
	}
	saved, err := s.q.InsertAgentConversationReply(ctx, tx, params)
	if err != nil {
		return fmt.Errorf("save conversation reply: %w", err)
	}
	if saved > 0 {
		if err := s.q.NotifyAgentConversationReply(ctx, tx, runID); err != nil {
			return fmt.Errorf("announce conversation reply: %w", err)
		}
	}
	if err := s.q.DeleteAgentConversationDraft(ctx, tx, runID); err != nil {
		return fmt.Errorf("delete conversation draft: %w", err)
	}
	return nil
}

// LiveConversation is what a client following a conversation sees change.
type LiveConversation struct {
	LastSeq  int64
	RunID    string // the newest turn's run
	RunState string
	Queued   int
	// CallID and Draft are the model call that is answering and its text so
	// far.
	CallID string
	Draft  string
	// Activity is the tool that call asked for last, if it said nothing
	// since.
	Activity string
	// PendingApprovals are the IDs of the calls that wait for a decision,
	// oldest first and joined with commas.
	PendingApprovals string
}

// Working reports whether a turn runs or waits.
func (l LiveConversation) Working() bool {
	return l.Queued > 0 || l.RunID != "" && !terminalState(l.RunState)
}

// FollowConversation reads a conversation's live state.
func (s *Store) FollowConversation(ctx context.Context, accountID, id string) (LiveConversation, error) {
	if !isUUID(id) {
		return LiveConversation{}, ErrConversationNotFound
	}
	row, err := s.q.AgentConversationLive(ctx, s.pool, sqlc.AgentConversationLiveParams{ConversationID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return LiveConversation{}, ErrConversationNotFound
	}
	if err != nil {
		return LiveConversation{}, fmt.Errorf("follow conversation: %w", err)
	}
	return LiveConversation{LastSeq: row.LastSeq, RunID: row.RunID, RunState: row.RunState, Queued: int(row.Queued), CallID: row.CallID, Draft: row.Draft,
		Activity: row.Activity, PendingApprovals: row.PendingApprovals}, nil
}

// AdvanceRunConversation starts the next turn of the conversation a run
// that ended belongs to, if any.
func (s *Store) AdvanceRunConversation(ctx context.Context, accountID, runID string) error {
	id, err := s.q.AgentRunConversation(ctx, s.pool, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's conversation: %w", err)
	}
	return s.advance(ctx, accountID, id)
}

// AdvanceConversations starts the next turn of up to
// api.AgentConversationBatch conversations that have a message waiting and
// no turn running. One that fails does not hold up the others.
func (s *Store) AdvanceConversations(ctx context.Context) error {
	rows, err := s.q.ListWaitingAgentConversations(ctx, s.pool, api.AgentConversationBatch)
	if err != nil {
		return fmt.Errorf("list waiting conversations: %w", err)
	}
	var errs []error
	for _, r := range rows {
		if err := s.advance(ctx, r.AccountID, r.ID); err != nil {
			errs = append(errs, fmt.Errorf("conversation %s: %w", r.ID, err))
		}
	}
	return errors.Join(errs...)
}

// advance starts the oldest waiting message's turn. A message that can never
// start fails with the reason and the next one is tried; one that finds the
// account's queue full keeps waiting.
func (s *Store) advance(ctx context.Context, accountID, id string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if errors.Is(err, ErrConversationNotFound) || err == nil && (c.RunID != "" || c.savingFiles || c.Person.State == TakeoverJoined) {
			return nil
		}
		if err != nil {
			return err
		}
		plan, err := s.q.AgentRunAccountPlan(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("read plan: %w", err)
		}
		if !api.Plan(plan).Valid() {
			return fmt.Errorf("agents: account %s has unknown plan %q", accountID, plan)
		}
		limits := PlanLimits(api.Plan(plan))
		for range c.Queued {
			next, err := s.q.NextAgentConversationMessage(ctx, tx, c.ID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("read the next message: %w", err)
			}
			err = s.startTurn(ctx, tx, accountID, c, turn{seq: next.Seq, content: next.Content, untrusted: next.Untrusted}, limits)
			if err == nil || queueFull(err) {
				return nil
			}
			if err := s.recordCustomerLimit(ctx, tx, accountID, c.TenantID, c.AgentName, err); err != nil {
				return err
			}
			code := refusalCode(err)
			if code == "" {
				return err
			}
			if err := s.q.FailAgentConversationMessage(ctx, tx, sqlc.FailAgentConversationMessageParams{ErrorCode: code, ConversationID: c.ID,
				Seq: next.Seq}); err != nil {
				return fmt.Errorf("fail message: %w", err)
			}
			if err := s.announceUnanswered(ctx, tx, accountID, c, next.Seq); err != nil {
				return err
			}
		}
		return nil
	})
}

// queueFull reports a refusal that passes when other runs end.
func queueFull(err error) bool {
	var limit *LimitError
	var customer *CustomerLimitError
	if errors.Is(err, ErrCustomerDayFull) {
		return false
	}
	if errors.Is(err, ErrCustomerShareFull) || errors.As(err, &customer) && customer.Limit == CustomerLimitAgentConcurrent {
		return true
	}
	return errors.As(err, &limit) && limit.Limit == "AgentRunQueuedPerAccount"
}

// refusalCode names why a waiting message cannot start; empty for an error
// that may pass.
func refusalCode(err error) string {
	var limit *LimitError
	var key *CustomerKeyError
	var spendCap *SpendCapError
	var customer *CustomerLimitError
	var connection *CustomerConnectionError
	switch {
	case errors.As(err, &customer):
		return "customer_limit_reached"
	case errors.As(err, &connection):
		return "connection_required"
	case errors.Is(err, ErrTenantSpendHeld):
		return "spend_held"
	case errors.Is(err, ErrCustomerPaymentRequired):
		return "payment_required"
	case errors.Is(err, ErrVisitorSignIn):
		return "sign_in_required"
	case errors.Is(err, ErrCustomerStartsPaused):
		return "starts_paused"
	case errors.Is(err, ErrCustomerFilesNotFound):
		return "files_missing"
	case errors.Is(err, ErrCustomerStartOff), errors.Is(err, ErrCustomerChatOff), errors.Is(err, ErrPlanExcludesAgent),
		errors.Is(err, ErrCustomerFilesOff), errors.Is(err, ErrCustomerFilesRequired):
		return "offer_unavailable"
	case errors.As(err, &limit), errors.Is(err, ErrCustomerDayFull):
		return "limit_reached"
	case errors.Is(err, ErrConversationBudget):
		return "conversation_budget_reached"
	case errors.As(err, &spendCap):
		return "spend_cap_reached"
	case errors.Is(err, ErrNotFound):
		return "agent_not_found"
	case errors.Is(err, ErrTenantInactive), errors.Is(err, ErrTenantNotFound):
		return "tenant_inactive"
	case errors.Is(err, ErrCheckoutUnavailable):
		return "checkout_unavailable"
	case errors.Is(err, ErrPresetNotOfferable), errors.Is(err, ErrTenantCurrency), errors.As(err, &key):
		return "offer_unavailable"
	}
	return ""
}

// recordConversationWorkspace keeps only the workspaces of the conversation's
// newest two turns, and those of as many conversations as the plan says.
func (s *Store) recordConversationWorkspace(ctx context.Context, tx pgx.Tx, accountID, conversationID string, plan api.Plan) error {
	if err := s.q.ExpireOlderConversationWorkspaces(ctx, tx, conversationID); err != nil {
		return fmt.Errorf("expire the conversation's older workspaces: %w", err)
	}
	kept := 0
	if plan.Valid() {
		kept = api.AgentConversationWorkspacesKept[plan.PlanIndex()]
	}
	if err := s.q.ExpireExtraConversationWorkspaces(ctx, tx, sqlc.ExpireExtraConversationWorkspacesParams{AccountID: accountID,
		Kept: int32(kept)}); err != nil {
		return fmt.Errorf("expire idle conversations' workspaces: %w", err)
	}
	return nil
}

// EndedConversation is a deleted or expired conversation to remove.
type EndedConversation struct {
	ID, AccountID string
}

// EndedConversations lists up to api.AgentConversationBatch conversations
// that were deleted or expired and whose last run has ended.
func (s *Store) EndedConversations(ctx context.Context) ([]EndedConversation, error) {
	rows, err := s.q.ListEndedAgentConversations(ctx, s.pool, api.AgentConversationBatch)
	if err != nil {
		return nil, fmt.Errorf("list ended conversations: %w", err)
	}
	out := make([]EndedConversation, 0, len(rows))
	for _, r := range rows {
		out = append(out, EndedConversation{ID: r.ID, AccountID: r.AccountID})
	}
	return out, nil
}

// ConversationFiles lists the keys of the output files of a conversation's
// runs, to delete before the conversation.
func (s *Store) ConversationFiles(ctx context.Context, id string) ([]string, error) {
	rows, err := s.q.AgentConversationOutputFiles(ctx, s.pool, id)
	if err != nil {
		return nil, fmt.Errorf("list conversation files: %w", err)
	}
	var keys []string
	for _, raw := range rows {
		var files []OutputFile
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, fmt.Errorf("decode output files: %w", err)
		}
		for _, f := range files {
			if f.Key != "" {
				keys = append(keys, f.Key)
			}
		}
	}
	return keys, nil
}

// RemoveConversation deletes an ended conversation with its messages and
// what was said in its runs. The runs stay with their usage, and its
// workspaces expire at once (ADR-20261224213000 §9). Messages that still wait
// in one that expired fail, and are announced.
func (s *Store) RemoveConversation(ctx context.Context, c EndedConversation) error {
	return s.locked(ctx, c.AccountID, func(tx pgx.Tx) error {
		eraseEvents := s.q.EraseAgentConversationWebhookDeliveries
		expired, err := s.failExpired(ctx, tx, c)
		if err != nil {
			return err
		}
		if expired {
			eraseEvents = s.q.EraseAgentConversationSentWebhooks
		}
		for _, erase := range []func(context.Context, sqlc.DBTX, string) error{s.q.EraseAgentConversationRunWebhooks,
			s.q.DropAgentConversationMemoryJobs, s.q.EraseAgentConversationMemories,
			s.q.DropAgentConversationGradings, s.q.EraseAgentConversationGradeReasons,
			s.q.EraseAgentConversationRuns, s.q.EraseAgentConversationOutputs,
			s.q.EraseAgentConversationTimelines, s.q.EraseAgentConversationApprovals, s.q.EraseAgentConversationCallerCalls, s.q.EraseAgentConversationDrafts,
			eraseEvents, s.q.DeleteAgentConversation} {
			if err := erase(ctx, tx, c.ID); err != nil {
				return fmt.Errorf("remove conversation %s: %w", c.ID, err)
			}
		}
		return nil
	})
}

// PruneConversationLeftovers expires the workspaces of conversations that no
// longer exist, and drops expired browser tokens.
func (s *Store) PruneConversationLeftovers(ctx context.Context) error {
	if err := s.q.ExpireOrphanConversationWorkspaces(ctx, s.pool); err != nil {
		return fmt.Errorf("expire orphan workspaces: %w", err)
	}
	if err := s.q.PruneAgentConversationTokens(ctx, s.pool); err != nil {
		return fmt.Errorf("prune conversation tokens: %w", err)
	}
	return nil
}

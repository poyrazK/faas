package outreach

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// Seal namespaces. Each names its row, so sealed bytes copied to another
// row do not open there.
const (
	keyNamespace     = "outreach-key:"
	messageNamespace = "outreach-message:"
)

// retryAfter is the wait after each failed attempt but the last.
var retryAfter = [api.CustomerOutreachMaxAttempts - 1]time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

// notification is the body of the Auth app's notify call (§2, §7).
type notification struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	IdempotencyKey string `json:"idempotency_key"`
}

// SealKey seals an Auth app's admin key for state.SaveCustomerOutreachKey.
func (s *Service) SealKey(appID, key string) ([]byte, error) {
	recipients, err := s.Host.Recipients()
	if err != nil {
		return nil, err
	}
	return secretbox.SealBytesTo(recipients, keyNamespace+appID, []byte(key), api.CustomerOutreachMaxKeyBytes)
}

func (s *Service) open(namespace string, sealed []byte) ([]byte, error) {
	got, plain, err := secretbox.OpenBytesMulti(s.Host.Identities(), sealed)
	if err != nil {
		return nil, err
	}
	if got != namespace {
		return nil, errors.New("outreach: sealed value belongs to another row")
	}
	return plain, nil
}

// SendDue sends every message that is due and returns how many the Auth
// apps accepted. Replicas share the work through the messages' leases.
func (s *Service) SendDue(ctx context.Context) int {
	store, ok := s.Host.Store().(state.CustomerOutreachStore)
	if !ok {
		return 0
	}
	var sent atomic.Int64
	var wg sync.WaitGroup
	slots := make(chan struct{}, api.CustomerOutreachSendAccounts)
	for after := ""; ctx.Err() == nil; {
		ids, err := store.CustomerOutreachDueAccounts(ctx, after, time.Now(), 100)
		if err != nil {
			s.Host.Log().Warn("customer outreach: due accounts", "err", err)
			break
		}
		for _, id := range ids {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-slots; wg.Done() }()
				sent.Add(int64(s.sendAccount(ctx, store, id)))
			}()
		}
		if len(ids) < 100 {
			break
		}
		after = ids[len(ids)-1]
	}
	wg.Wait()
	return int(sent.Load())
}

// sendAccount sends the account's due messages one by one. It stops at the
// first that must be tried again: the Auth app is most likely down.
func (s *Service) sendAccount(ctx context.Context, store state.CustomerOutreachStore, accountID string) int {
	acct, err := s.Host.Store().AccountByID(ctx, accountID)
	if err != nil {
		s.Host.Log().Warn("customer outreach: load account", "account_id", accountID, "err", err)
		return 0
	}
	if !s.Host.Enabled(acct) {
		return 0 // its messages wait, and expire
	}
	sent := 0
	for range api.CustomerOutreachSendsPerPass {
		if ctx.Err() != nil {
			return sent
		}
		claim, err := store.ClaimCustomerOutreach(ctx, acct.ID, time.Now())
		if errors.Is(err, state.ErrNotFound) {
			return sent
		}
		if err != nil {
			s.Host.Log().Warn("customer outreach: claim", "account_id", acct.ID, "err", err)
			return sent
		}
		out, err := s.deliver(ctx, store, acct, claim)
		if errors.Is(err, state.ErrConflict) {
			continue // another replica has it now
		}
		if err != nil {
			s.Host.Log().Warn("customer outreach: send", "account_id", acct.ID, "message_id", claim.ID, "attempt", claim.Attempts, "err", err)
		}
		if err := record(ctx, store, claim, out); err != nil && !errors.Is(err, state.ErrConflict) {
			s.Host.Log().Warn("customer outreach: record", "account_id", acct.ID, "message_id", claim.ID, "err", err)
			return sent
		}
		if out.Status == state.CustomerOutreachStatusSent {
			sent++
		}
		if out.Status == "" {
			return sent
		}
	}
	return sent
}

// record stores an attempt's outcome, also while apid stops: a lost answer
// would count as a second attempt. An outcome without a status is tried
// again.
func record(ctx context.Context, store state.CustomerOutreachStore, claim state.CustomerOutreachClaim, out state.CustomerOutreachResult) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := time.Now()
	if out.Status == "" && claim.Attempts <= len(retryAfter) {
		return store.RetryCustomerOutreach(ctx, claim.ID, claim.LeaseID, now.Add(retryAfter[max(claim.Attempts, 1)-1]), out.Unknown)
	}
	if out.Status == "" {
		out.Status, out.Reason = state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonRetryExhausted
	}
	return store.FinishCustomerOutreach(ctx, claim.ID, claim.LeaseID, out, now)
}

func ended(status, reason string) state.CustomerOutreachResult {
	return state.CustomerOutreachResult{Status: status, Reason: reason}
}

// deliver checks the claimed message again and mails it. An error with an
// empty status is tried again; state.ErrConflict means the lease is lost.
func (s *Service) deliver(ctx context.Context, store state.CustomerOutreachStore, acct state.Account, claim state.CustomerOutreachClaim) (state.CustomerOutreachResult, error) {
	var again state.CustomerOutreachResult
	targets, err := store.CustomerOutreachTargets(ctx, acct.ID, claim.TenantID, claim.AppID)
	if err != nil {
		return again, err
	}
	target, ok := targets[claim.TenantID]
	if !ok || claim.OrgID != "" && target.OrgID != claim.OrgID {
		return ended(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonNoOrganization), nil
	}
	if len(target.KeySealed) == 0 {
		return ended(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonNoKey), nil
	}
	now := time.Now()
	c, err := s.currentCause(ctx, acct, claim.CustomerOutreachMessage, target, now)
	if err != nil {
		return again, err
	}
	if c == nil {
		return ended(state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonCauseGone), nil
	}
	app, err := s.Host.Store().AppByID(ctx, target.AppID)
	if err != nil {
		return again, err
	}
	key, err := s.open(keyNamespace+target.AppID, target.KeySealed)
	if err != nil {
		return again, fmt.Errorf("open the Auth key: %w", err)
	}
	payload, err := s.payload(ctx, store, acct, claim, target, c)
	if err != nil {
		return again, err
	}
	return s.notify(ctx, s.Host.AppOrigin(app)+"/admin/v1/orgs/"+target.OrgID+"/notify", string(key), payload)
}

// currentCause is what the message is about while that is still so; nil when
// the customer has paid, chosen a plan or recovered (§3). A message about
// another plan or date than today's is not sent either: the next pass writes
// one that is right.
func (s *Service) currentCause(ctx context.Context, acct state.Account, msg state.CustomerOutreachMessage, target state.CustomerOutreachTarget, now time.Time) (*cause, error) {
	on := map[string]bool{msg.Trigger: s.triggerAvailable(acct, msg.Trigger)}
	sig, err := s.readSignals(ctx, acct, on, now)
	if err != nil {
		return nil, err
	}
	c, err := s.firstCause(ctx, acct, msg.TenantID, target.Suspended, sig, on, now)
	if err != nil {
		return nil, err
	}
	if c == nil {
		if msg.Trigger != state.CustomerOutreachHealthDrop || !on[msg.Trigger] || target.Suspended {
			return nil, nil
		}
		low, err := s.stillLow(ctx, acct.ID, msg, sig.health[msg.TenantID])
		if err != nil || !low {
			return nil, err
		}
		return &cause{}, nil
	}
	sameDate := (c.draft.CauseAt == nil) == (msg.CauseAt == nil) && (msg.CauseAt == nil || c.draft.CauseAt.Equal(*msg.CauseAt))
	if c.draft.PlanID != msg.PlanID || !sameDate {
		return nil, nil
	}
	return c, nil
}

// stillLow: a draft may be approved days after the drop. It is still right
// while the score is a drop's worth below its high from before the message.
func (s *Service) stillLow(ctx context.Context, accountID string, msg state.CustomerOutreachMessage, h state.PlatformTenantHealth) (bool, error) {
	store, ok := s.Host.Store().(state.PlatformTenantHealthStore)
	if !ok || h.Owner.Band == "" || h.Owner.Band == api.CustomerHealthUnknown {
		return false, nil
	}
	days, err := store.AccountPlatformTenantHealthDays(ctx, accountID, msg.CreatedAt.Add(-api.CustomerHealthDropWindow))
	if err != nil {
		return false, err
	}
	for _, day := range days[msg.TenantID] {
		if day.Band != api.CustomerHealthUnknown && day.Score-h.Owner.Score >= api.CustomerHealthDropPoints {
			return true, nil
		}
	}
	return false, nil
}

// payload is the bytes to send: those of an earlier attempt, or new ones,
// sealed and stored before anything is sent (§7).
func (s *Service) payload(ctx context.Context, store state.CustomerOutreachStore, acct state.Account, claim state.CustomerOutreachClaim,
	target state.CustomerOutreachTarget, c *cause) ([]byte, error) {
	if len(claim.PayloadSealed) > 0 {
		return s.open(messageNamespace+claim.ID, claim.PayloadSealed)
	}
	facts, err := s.facts(ctx, acct, claim.CustomerOutreachMessage, target, c)
	if err != nil {
		return nil, err
	}
	token, hash := newStopToken()
	facts.StopURL = s.Host.PublicOrigin() + StopPath + "?t=" + token
	note := notification{IdempotencyKey: claim.ID}
	if note.Title, note.Body, err = text(ctx, store, acct.ID, claim.Trigger, facts); err != nil {
		return nil, err
	}
	plain, err := json.Marshal(note)
	if err != nil {
		return nil, err
	}
	recipients, err := s.Host.Recipients()
	if err != nil {
		return nil, err
	}
	sealed, err := secretbox.SealBytesTo(recipients, messageNamespace+claim.ID, plain, 0)
	if err != nil {
		return nil, err
	}
	return plain, store.SetCustomerOutreachPayload(ctx, claim.ID, claim.LeaseID, state.CustomerOutreachPayload{
		Sealed: sealed, StopTokenSHA256: hash, AppID: target.AppID, OrgID: target.OrgID})
}

// facts fill the message's text, all but the stop link.
func (s *Service) facts(ctx context.Context, acct state.Account, msg state.CustomerOutreachMessage, target state.CustomerOutreachTarget, c *cause) (Facts, error) {
	out := Facts{Customer: target.CustomerName, Plan: c.planName}
	if msg.CauseAt != nil {
		out.EndsAt = *msg.CauseAt
	}
	if msg.Trigger != state.CustomerOutreachTrialEnding && msg.Trigger != state.CustomerOutreachUpgrade {
		return out, nil
	}
	var err error
	out.Link, err = s.Host.PlanLink(ctx, acct, msg.TenantID, api.CustomerOutreachLinkTTL)
	return out, err
}

// text is the trigger's title and body: the owner's, or the built-in ones.
func text(ctx context.Context, store state.CustomerOutreachStore, accountID, trigger string, f Facts) (string, string, error) {
	settings, err := store.CustomerOutreachSettings(ctx, accountID)
	if err != nil {
		return "", "", err
	}
	var own state.CustomerOutreachSetting
	for _, setting := range settings {
		if setting.Trigger == trigger {
			own = setting
		}
	}
	return Render(trigger, own.Title, own.Body, f)
}

// newStopToken is a stop link's token and what is stored of it.
func newStopToken() (string, []byte) {
	raw := make([]byte, stopTokenBytes)
	_, _ = rand.Read(raw) // never fails
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	return token, hash[:]
}

// notify calls the Auth app once. It mails members one by one and stops at
// the first failure, so any 5xx, like a lost answer, may have reached some.
func (s *Service) notify(ctx context.Context, endpoint, key string, payload []byte) (state.CustomerOutreachResult, error) {
	var again state.CustomerOutreachResult
	ctx, cancel := context.WithTimeout(ctx, api.CustomerOutreachSendTimeout)
	defer cancel()
	var written atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { written.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return again, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{}
	if s.Client != nil {
		client = *s.Client
	}
	// The key must not follow a redirect.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		again.Unknown = written.Load()
		return again, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch status := resp.StatusCode; {
	case status >= 200 && status < 300:
		var answer struct {
			Sent *int `json:"sent"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer) == nil && answer.Sent != nil && *answer.Sent == 0 {
			// The organization has no owner or admin with an address.
			return ended(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonNoOrganization), nil
		}
		return ended(state.CustomerOutreachStatusSent, ""), nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ended(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonKeyRefused), fmt.Errorf("the Auth app answered %d", status)
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
		again.Unknown = status >= 500
		return again, fmt.Errorf("the Auth app answered %d", status)
	default:
		return ended(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonRejected), fmt.Errorf("the Auth app answered %d", status)
	}
}

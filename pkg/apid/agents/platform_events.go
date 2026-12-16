package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func platformEventDescription() string {
	types := agentstore.PlatformEventTypes()
	var pairs []string
	for _, source := range slices.Sorted(maps.Keys(types)) {
		pairs = append(pairs, source+" supports "+strings.Join(types[source], ", "))
	}
	return strings.Join(pairs, ". ") + ". Watch app parking and waking from a different app."
}

func (h *Handler) subscribeEvent(ctx context.Context, owner agentstore.EventOwner, grant CallbackToken, inv rapInvocation, caller *CallbackCaller, now time.Time) (any, error) {
	var args struct {
		WebhookID string    `json:"webhook_id"`
		Event     string    `json:"event"`
		WatchID   string    `json:"watch_id"`
		Source    string    `json:"source"`
		App       string    `json:"app"`
		Until     time.Time `json:"until"`
	}
	if !eventArgs(inv.Arguments, &args) || !ValidCallbackID(args.Event, 64) {
		return nil, errBadEventArgs
	}
	sub := agentstore.EventSubscription{WebhookID: args.WebhookID, ToolCallID: inv.ID, Event: args.Event, Source: args.Source,
		App: args.App, WatchID: args.WatchID, ExpiresAt: args.Until.UTC().Truncate(time.Microsecond)}
	if args.Source == "" {
		if args.App != "" || !eventUUID(args.WebhookID) || args.WatchID != "" && !eventUUID(args.WatchID) {
			return nil, fmt.Errorf("%w: choose a platform source or a webhook_id", errBadEventArgs)
		}
		return h.EventSubscriptions.SubscribeEvent(ctx, owner, sub, now)
	}
	if args.WebhookID != "" || args.WatchID != "" || !slices.Contains(agentstore.PlatformEventTypes()[args.Source], args.Event) {
		return nil, agentstore.ErrEventFilter
	}
	in := agentstore.PlatformRegistration{Owner: owner, IssuedAt: grant.IssuedAt, EventSubscription: sub}
	if args.App != "" && caller.AppID == "" && caller.ResolveEventApp != nil {
		id, problem := caller.ResolveEventApp(ctx, args.App)
		if problem != nil && problem.Status >= 500 {
			return nil, errors.New("platform event app lookup unavailable")
		}
		if problem != nil || !eventUUID(id) {
			return nil, agentstore.ErrNotFound
		}
		in.AuthorizedAppID = id
	}
	return h.EventSubscriptions.SubscribePlatformEvent(ctx, in, now)
}

// DeliverPlatformEvents leases pending receipts across apid replicas. Only
// a confirmed append is marked delivered. A lost confirmation is safe to
// retry because the original receipt fixes the inbox idempotency key.
func (h *Handler) DeliverPlatformEvents(ctx context.Context) (int, error) {
	if h.EventSubscriptions == nil || !h.callbacksConfigured() {
		return 0, nil
	}
	batch, err := h.EventSubscriptions.ClaimPlatformEvents(ctx, h.now(), runCallbackBatch)
	if err != nil {
		return 0, err
	}
	var failures []error
	n := 0
	for _, delivery := range batch {
		ok, err := h.deliverPlatformEvent(ctx, delivery)
		if err != nil {
			failures = append(failures, fmt.Errorf("subscription %s: %w", delivery.SubscriptionID, err))
		} else if ok {
			n++
		}
	}
	return n, errors.Join(failures...)
}

func (h *Handler) deliverPlatformEvent(ctx context.Context, d agentstore.PlatformDelivery) (bool, error) {
	o := d.Owner
	grant := CallbackToken{AccountID: o.AccountID, EndpointID: o.EndpointID, ThreadID: o.ThreadID, IssuedAt: d.IssuedAt,
		IssuerOrgID: o.IssuerOrg, IssuerAccountID: o.IssuerAccount, IssuerOrgVersion: o.IssuerRevision, Kinds: []string{api.AgentCallbackKindEvent}}
	live, err := h.threadReceives(ctx, grant)
	if err != nil || !live || !h.now().Before(d.ExpiresAt) {
		return false, err
	}
	if problem := h.admit(ctx, grant); problem != nil {
		if problem == errCallbackGone {
			return false, nil
		}
		return false, errors.New(problem.Title)
	}
	if problem := h.publishSubscriptionEvent(ctx, grant, d.SubscriptionID, d.ToolCallID, d.EventID, d.Body); problem != nil {
		return false, errors.New(problem.Title)
	}
	return true, h.EventSubscriptions.MarkPlatformDelivered(ctx, d.SubscriptionID, d.EventID, h.now())
}

func (h *Handler) publishSubscriptionEvent(ctx context.Context, grant CallbackToken, subID, callID, eventID string, body []byte) *api.Problem {
	payload, err := json.Marshal(rapSubscriptionEventMessage{Type: rapSubscriptionEvent, GroupID: grant.ThreadID, ToolCallID: callID, Text: string(body)})
	if err != nil {
		return api.ErrValidation("invalid event")
	}
	post := api.AgentCallbackPost{Kind: api.AgentCallbackKindEvent, MessageID: rapMessageID("evt-", subID+":"+eventID), Data: payload}
	if problem := checkCallbackPost(grant, post); problem != nil {
		return problem
	}
	ctx = privateInbox(ctx, grant)
	_, problem := h.publish(ctx, grant, post)
	return problem
}

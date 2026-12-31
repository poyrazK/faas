package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state"
)

// GitHub pull request events start automations (ADR-20261027090010 §9). githubd's
// delivery worker hands apid each pull_request delivery it forwards; apid
// publishes it as a gregale.github platform event of the installation's
// account. The events trigger captures the account's workflows whose event
// trigger matches, so one of them can run an agent step on the pull request.
// Only accounts the agents capability is released to receive the events.

// Reasons a GitHub event is not published.
const (
	GitHubEventSkippedNoAccount  = "no_account"
	GitHubEventSkippedNotEnabled = "not_enabled"
)

// ErrGitHubEventConflict means the delivery ID already names a different event.
var ErrGitHubEventConflict = errors.New("github event: delivery already published with different content")

// GitHubEventStore resolves the installation's account and accepts the event.
type GitHubEventStore interface {
	state.GitHubEventStore
	AccountByID(ctx context.Context, id string) (state.Account, error)
	ListMatchingEventWorkflows(ctx context.Context, accountID, source, eventType, after string, limit int) ([]state.PublishedEventRecipient, error)
}

// GitHubEvents publishes githubd's forwarded deliveries.
type GitHubEvents struct {
	Store GitHubEventStore
	// Allowed decides the agents capability; nil publishes nothing.
	Allowed func(state.Account) bool
	// Notify wakes schedd's event fanout after a new event.
	Notify func(context.Context)
	// Subscriptions publishes the event to the threads subscribed to it
	// with gregale_github_subscribe (Handler.DeliverGitHubEvent). It runs for
	// a repeated delivery too, since a failure makes githubd retry it; nil
	// publishes to none.
	Subscriptions func(ctx context.Context, accountID, deliveryID string, event api.GitHubPullRequestEvent) error
	// Observe receives verified installation deliveries independently of agent capabilities.
	Observe func(context.Context, state.Account, api.GitHubPullRequestEvent) error
	// Reruns receives requests to run an account's Checks again.
	Reruns func(context.Context, state.Account, api.GitHubCheckRerunEvent) error
	// Pushes receives pushes to branches.
	Pushes func(context.Context, state.Account, api.GitHubPushEvent) error
	Now    func() time.Time
}

// GitHubEventResult says what one delivery published.
type GitHubEventResult struct {
	AccountID string
	Published bool
	Duplicate bool
	Skipped   string
}

// Publish publishes one delivery. A repeated delivery publishes nothing
// twice: the delivery ID is the event ID.
func (g *GitHubEvents) Publish(ctx context.Context, deliveryID string, installationID int64, eventType string, data []byte) (GitHubEventResult, error) {
	event, err := decodeGitHubEvent(deliveryID, installationID, eventType, data)
	if err != nil {
		return GitHubEventResult{}, err
	}
	acct, found, err := g.account(ctx, installationID)
	if err != nil {
		return GitHubEventResult{}, err
	}
	if !found {
		return GitHubEventResult{Skipped: GitHubEventSkippedNoAccount}, nil
	}
	if acct.Active() && g.Observe != nil {
		if err := g.Observe(ctx, acct, event); err != nil {
			return GitHubEventResult{}, fmt.Errorf("observe github event: %w", err)
		}
	}
	if !acct.Active() || g.Allowed == nil || !g.Allowed(acct) {
		return GitHubEventResult{AccountID: acct.ID, Skipped: GitHubEventSkippedNotEnabled}, nil
	}
	duplicate, err := g.accept(ctx, acct.ID, deliveryID, event.Type(), event)
	if err != nil {
		return GitHubEventResult{}, err
	}
	if g.Subscriptions != nil {
		if err := g.Subscriptions(ctx, acct.ID, deliveryID, event); err != nil {
			return GitHubEventResult{}, fmt.Errorf("publish github event to subscriptions: %w", err)
		}
	}
	return GitHubEventResult{AccountID: acct.ID, Published: true, Duplicate: duplicate}, nil
}

// Comment publishes a person's request to an agent (ADR-20261225190000). Only
// workflows start from it: it is no pull request activity.
func (g *GitHubEvents) Comment(ctx context.Context, deliveryID string, installationID int64, data []byte) (GitHubEventResult, error) {
	var event api.GitHubPullRequestCommentEvent
	published, duplicate := false, false
	result, err := g.handOver(ctx, deliveryID, installationID, data, &event, func() (int64, error) { return event.InstallationID, event.Validate() },
		func(acct state.Account) (err error) {
			duplicate, err = g.accept(ctx, acct.ID, deliveryID, api.GitHubPullRequestCommentEventType, event)
			published = err == nil
			return err
		})
	result.Published, result.Duplicate = published, duplicate
	return result, err
}

// Automation publishes an issue or a push when a workflow of the account starts
// from it. Busy repositories send many that nobody waits for.
func (g *GitHubEvents) Automation(ctx context.Context, deliveryID string, installationID int64, eventType string, data []byte) (GitHubEventResult, error) {
	var event any
	var check func() (int64, error)
	if eventType == api.GitHubPushAutomationEventType {
		push := &api.GitHubPushEvent{}
		event, check = push, func() (int64, error) { return push.InstallationID, push.Validate() }
	} else {
		issue := &api.GitHubIssueEvent{}
		event, check = issue, func() (int64, error) {
			err := issue.Validate()
			if err == nil && issue.Type() != eventType {
				err = fmt.Errorf("%w: data does not match the event type", api.ErrGitHubEventInvalid)
			}
			return issue.InstallationID, err
		}
	}
	published, duplicate := false, false
	result, err := g.handOver(ctx, deliveryID, installationID, data, event, check, func(acct state.Account) error {
		heard, err := g.Store.ListMatchingEventWorkflows(ctx, acct.ID, api.GitHubEventSource, eventType, "", 1)
		if err != nil || len(heard) == 0 {
			return err
		}
		duplicate, err = g.accept(ctx, acct.ID, deliveryID, eventType, event)
		published = err == nil
		return err
	})
	result.Published, result.Duplicate = published, duplicate
	return result, err
}

// accept stores the event and wakes the fanout, unless it is a repeat.
func (g *GitHubEvents) accept(ctx context.Context, accountID, deliveryID, eventType string, event any) (duplicate bool, err error) {
	payload, err := gitHubEventPayload(accountID, deliveryID, eventType, event, g.now())
	if err != nil {
		return false, err
	}
	accepted, err := g.Store.AcceptPublishedEvent(ctx, "githubd", accountID, payload)
	if errors.Is(err, state.ErrConflict) {
		return false, ErrGitHubEventConflict
	}
	if err != nil {
		return false, fmt.Errorf("publish github event: %w", err)
	}
	if !accepted.Duplicate && g.Notify != nil {
		g.Notify(ctx)
	}
	return accepted.Duplicate, nil
}

// account resolves the installation's account, or reports false without one.
func (g *GitHubEvents) account(ctx context.Context, installationID int64) (state.Account, bool, error) {
	accountID, err := g.Store.AccountIDByGitHubInstallation(ctx, installationID)
	if errors.Is(err, state.ErrNotFound) {
		return state.Account{}, false, nil
	}
	if err != nil {
		return state.Account{}, false, fmt.Errorf("resolve installation account: %w", err)
	}
	acct, err := g.Store.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return state.Account{}, false, nil
	}
	if err != nil {
		return state.Account{}, false, fmt.Errorf("read installation account: %w", err)
	}
	return acct, true, nil
}

// Rerun hands a request to run Checks again to the feature that owns them. It
// publishes nothing: no automation starts from a re-run.
func (g *GitHubEvents) Rerun(ctx context.Context, deliveryID string, installationID int64, data []byte) (GitHubEventResult, error) {
	var event api.GitHubCheckRerunEvent
	return g.handOver(ctx, deliveryID, installationID, data, &event, func() (int64, error) { return event.InstallationID, event.Validate() },
		func(acct state.Account) error {
			if g.Reruns == nil {
				return nil
			}
			return g.Reruns(ctx, acct, event)
		})
}

// Push hands a push to a branch to Pushes. It publishes nothing either.
func (g *GitHubEvents) Push(ctx context.Context, deliveryID string, installationID int64, data []byte) (GitHubEventResult, error) {
	var event api.GitHubPushEvent
	return g.handOver(ctx, deliveryID, installationID, data, &event, func() (int64, error) { return event.InstallationID, event.Validate() },
		func(acct state.Account) error {
			if g.Pushes == nil {
				return nil
			}
			return g.Pushes(ctx, acct, event)
		})
}

// handOver decodes an unpublished event and gives it to its feature when the
// installation's account may use agents.
func (g *GitHubEvents) handOver(ctx context.Context, deliveryID string, installationID int64, data []byte, event any,
	check func() (int64, error), handle func(state.Account) error) (GitHubEventResult, error) {
	if err := decodeGitHubEventData(deliveryID, data, event); err != nil {
		return GitHubEventResult{}, err
	}
	named, err := check()
	if err != nil {
		return GitHubEventResult{}, err
	}
	if named != installationID {
		return GitHubEventResult{}, fmt.Errorf("%w: data does not match the installation", api.ErrGitHubEventInvalid)
	}
	acct, found, err := g.account(ctx, installationID)
	if err != nil {
		return GitHubEventResult{}, err
	}
	if !found {
		return GitHubEventResult{Skipped: GitHubEventSkippedNoAccount}, nil
	}
	if !acct.Active() || g.Allowed == nil || !g.Allowed(acct) {
		return GitHubEventResult{AccountID: acct.ID, Skipped: GitHubEventSkippedNotEnabled}, nil
	}
	if err := handle(acct); err != nil {
		return GitHubEventResult{}, fmt.Errorf("handle github event: %w", err)
	}
	return GitHubEventResult{AccountID: acct.ID}, nil
}

func (g *GitHubEvents) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// decodeGitHubEvent reads the bounded event githubd built and checks it
// matches the request around it.
func decodeGitHubEvent(deliveryID string, installationID int64, eventType string, data []byte) (api.GitHubPullRequestEvent, error) {
	var event api.GitHubPullRequestEvent
	if err := decodeGitHubEventData(deliveryID, data, &event); err != nil {
		return event, err
	}
	if err := event.Validate(); err != nil {
		return event, err
	}
	if event.InstallationID != installationID || event.Type() != eventType {
		return event, fmt.Errorf("%w: data does not match the installation or event type", api.ErrGitHubEventInvalid)
	}
	return event, nil
}

func decodeGitHubEventData(deliveryID string, data []byte, event any) error {
	if id, err := uuid.Parse(deliveryID); err != nil || id.String() != deliveryID {
		return fmt.Errorf("%w: delivery_id must be a lowercase GUID", api.ErrGitHubEventInvalid)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(event); err != nil {
		return fmt.Errorf("%w: data: %w", api.ErrGitHubEventInvalid, err)
	}
	return nil
}

func gitHubEventPayload(accountID, deliveryID, eventType string, event any, now time.Time) ([]byte, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	envelope, err := (eventcontract.Envelope{ID: deliveryID, Source: api.GitHubEventSource, Type: eventType, Data: data}).Normalize(accountID, now)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", api.ErrGitHubEventInvalid, err)
	}
	return json.Marshal(envelope)
}

package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type EventRoutingImpactStore interface {
	PreviewEventRoutingImpact(context.Context, string, string, api.EventRoutingImpactRequest) (api.EventRoutingImpactResponse, error)
}

var ErrEventRoutingImpactQuery = errors.New("invalid event routing impact query")

func validateEventRoutingImpact(accountID, appID string, req *api.EventRoutingImpactRequest) ([]eventcontract.Subscription, time.Time, error) {
	if _, err := uuid.Parse(accountID); err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: account identifier must be a UUID", ErrEventRoutingImpactQuery)
	}
	if _, err := uuid.Parse(appID); err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: app identifier must be a UUID", ErrEventRoutingImpactQuery)
	}
	if err := req.Validate(); err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %w", ErrEventRoutingImpactQuery, err)
	}
	req.From, req.Until = req.From.UTC(), req.Until.UTC()
	cutoff := minTime(time.Now().UTC(), req.Until)
	if !req.From.Before(cutoff) {
		return nil, time.Time{}, fmt.Errorf("%w: from must precede the acceptance cutoff", ErrEventRoutingImpactQuery)
	}
	if req.Limit == 0 {
		req.Limit = api.EventReplayPreviewPageDefault
	}
	proposed, err := eventRoutingImpactProposed(accountID, req.EventSubscriptions)
	return proposed, cutoff, err
}

func eventRoutingImpactProposed(accountID string, specs []api.EventSubscriptionSpec) ([]eventcontract.Subscription, error) {
	proposed := make([]eventcontract.Subscription, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for i, spec := range specs {
		sub := eventcontract.Subscription{AccountID: accountID, Source: spec.Source, Type: spec.Type, Filter: spec.Filter}
		if err := validateEventRoutingImpactSubscription(&sub, spec.SchemaVersions, seen); err != nil {
			return nil, fmt.Errorf("%w: subscription #%d: %w", ErrEventRoutingImpactQuery, i+1, err)
		}
		proposed = append(proposed, sub)
	}
	return proposed, nil
}

func validateEventRoutingImpactSubscription(sub *eventcontract.Subscription, versions []string, seen map[string]bool) error {
	var err error
	sub.SchemaVersions, err = api.NormalizeEventSchemaVersions(versions)
	if err != nil {
		return err
	}
	if err := sub.Validate(); err != nil {
		return err
	}
	if err := eventcontract.ValidateFilter(sub.Filter); err != nil {
		return err
	}
	key, err := eventSubscriptionKey(sub.Source, sub.Type, sub.Filter)
	if err != nil {
		return err
	}
	if seen[key] {
		return errors.New("duplicate source, type, and filter")
	}
	seen[key] = true
	return nil
}

func (s *PgStore) PreviewEventRoutingImpact(ctx context.Context, accountID, appID string, req api.EventRoutingImpactRequest) (api.EventRoutingImpactResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	proposed, cutoff, err := validateEventRoutingImpact(accountID, appID, &req)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.EventReplayPreviewReadTimeout)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	q := sqlc.New()
	app, err := q.WorkflowEventReplayPreviewApp(ctx, tx, sqlc.WorkflowEventReplayPreviewAppParams{AppID: mustPgUUID(appID), AccountID: mustPgUUID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.EventRoutingImpactResponse{}, ErrNotFound
	}
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	subscriptions, err := q.ListEventSubscriptionsForApp(ctx, tx, app.ID)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	candidates, err := pgEventRoutingImpactCandidates(ctx, tx, accountID, appID, req, cutoff)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	result, err := evaluateEventRoutingImpact(ctx, uuid.MustParse(accountID).String(), req, cutoff, pgEventRoutingMatchers(subscriptions), proposed, candidates)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	return result, tx.Commit(ctx)
}

func pgEventRoutingMatchers(subscriptions []sqlc.EventSubscription) []eventcontract.Subscription {
	active := make([]eventcontract.Subscription, 0, len(subscriptions))
	for _, sub := range subscriptions {
		if sub.Enabled && sub.DeploymentScope == "" && !sub.EnvironmentID.Valid {
			active = append(active, eventcontract.Subscription{AccountID: uuidFromPgtype(sub.AccountID).String(), Source: sub.Source, Type: sub.Type, Filter: sub.Filter, SchemaVersions: sub.SchemaVersions})
		}
	}
	return active
}

func pgEventRoutingImpactCandidates(ctx context.Context, tx pgx.Tx, accountID, appID string, req api.EventRoutingImpactRequest, cutoff time.Time) ([]retainedEventCandidate, error) {
	rows, err := sqlc.New().EventRoutingImpactCandidates(ctx, tx, sqlc.EventRoutingImpactCandidatesParams{
		AccountID: mustPgUUID(accountID), AppID: uuid.MustParse(appID).String(),
		FromAt: eventReplayPreviewPgBoundary(req.From), CutoffAt: eventReplayPreviewPgBoundary(cutoff), PageLimit: int32(req.Limit + 1),
	})
	if err != nil {
		return nil, err
	}
	candidates := make([]retainedEventCandidate, 0, len(rows))
	for _, row := range rows {
		candidates = append(candidates, retainedEventCandidate{id: row.ID, acceptedAt: timeFromPgtype(row.CreatedAt), payload: row.Payload})
	}
	return candidates, nil
}

func (m *MemStore) PreviewEventRoutingImpact(ctx context.Context, accountID, appID string, req api.EventRoutingImpactRequest) (api.EventRoutingImpactResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	proposed, cutoff, err := validateEventRoutingImpact(accountID, appID, &req)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	appID = canonicalMemUUID(appID)
	app, ok := m.eventSubscriptionAppLocked(appID)
	if !ok || app.Status == AppDeleted || !sameMemUUID(app.AccountID, accountID) {
		return api.EventRoutingImpactResponse{}, ErrNotFound
	}
	active, candidates, err := m.eventRoutingImpactInputsLocked(ctx, accountID, appID, req, cutoff)
	if err != nil {
		return api.EventRoutingImpactResponse{}, err
	}
	return evaluateEventRoutingImpact(ctx, app.AccountID, req, cutoff, active, proposed, candidates)
}

func (m *MemStore) eventRoutingImpactMatchersLocked(accountID, appID string) []eventcontract.Subscription {
	active := []eventcontract.Subscription{}
	for _, sub := range m.eventSubscriptions {
		if sub.Enabled && sub.DeploymentScope == "" && sub.EnvironmentID == "" && sub.AppID == appID && sameMemUUID(sub.AccountID, accountID) {
			active = append(active, eventcontract.Subscription{AccountID: sub.AccountID, Source: sub.Source, Type: sub.Type, Filter: sub.Filter, SchemaVersions: sub.SchemaVersions})
		}
	}
	return active
}

func (m *MemStore) eventRoutingImpactInputsLocked(ctx context.Context, accountID, appID string, req api.EventRoutingImpactRequest, cutoff time.Time) ([]eventcontract.Subscription, []retainedEventCandidate, error) {
	active := m.eventRoutingImpactMatchersLocked(accountID, appID)
	accountPrefix := canonicalMemUUID(accountID) + "\x00"
	candidates := make([]retainedEventCandidate, 0, req.Limit+1)
	for key, work := range m.eventFanout {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if !strings.HasPrefix(key, accountPrefix) || work.CreatedAt.Before(req.From) || !work.CreatedAt.Before(cutoff) ||
			!memEventInEnvironment(work.Payload, "") || !m.eventAppInProducerReachLocked(accountID, work.Payload, appID) {
			continue
		}
		candidates = retainEarliestEventCandidate(candidates, retainedEventCandidate{id: work.ID, acceptedAt: work.CreatedAt, payload: work.Payload}, req.Limit+1)
	}
	return active, candidates, nil
}

type eventRoutingImpactGroup struct {
	source, typ      string
	active, proposed []eventcontract.Subscription
}

func groupEventRoutingImpact(active, proposed []eventcontract.Subscription) []eventRoutingImpactGroup {
	type pattern struct{ source, typ string }
	groups := make(map[pattern]*eventRoutingImpactGroup)
	groupFor := func(sub eventcontract.Subscription) *eventRoutingImpactGroup {
		key := pattern{sub.Source, sub.Type}
		if groups[key] == nil {
			groups[key] = &eventRoutingImpactGroup{source: sub.Source, typ: sub.Type}
		}
		return groups[key]
	}
	for _, sub := range active {
		g := groupFor(sub)
		g.active = append(g.active, sub)
	}
	for _, sub := range proposed {
		g := groupFor(sub)
		g.proposed = append(g.proposed, sub)
	}
	out := make([]eventRoutingImpactGroup, 0, len(groups))
	for _, group := range groups {
		out = append(out, *group)
	}
	slices.SortFunc(out, func(a, b eventRoutingImpactGroup) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.typ, b.typ))
	})
	return out
}

func evaluateEventRoutingImpact(ctx context.Context, accountID string, req api.EventRoutingImpactRequest, cutoff time.Time, active, proposed []eventcontract.Subscription, candidates []retainedEventCandidate) (api.EventRoutingImpactResponse, error) {
	result := api.EventRoutingImpactResponse{
		From: req.From, Until: req.Until, CutoffAt: cutoff, Truncated: len(candidates) > req.Limit,
		GainReasons: map[string]int{}, LossReasons: map[string]int{}, Examples: []api.EventRoutingImpactExample{},
	}
	groups := groupEventRoutingImpact(active, proposed)
	for _, row := range candidates[:min(len(candidates), req.Limit)] {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		event, err := decodeRetainedEvent(row, accountID)
		if err != nil {
			return result, err
		}
		if err := addEventRoutingImpact(ctx, &result, event, row.acceptedAt, groups); err != nil {
			return result, err
		}
	}
	return result, ctx.Err()
}

func addEventRoutingImpact(ctx context.Context, result *api.EventRoutingImpactResponse, event eventcontract.Envelope, acceptedAt time.Time, groups []eventRoutingImpactGroup) error {
	result.ExaminedCount++
	gains, losses := map[string]bool{}, map[string]bool{}
	var changes []api.EventRoutingImpactChange
	for _, group := range groups {
		before, beforeReasons, err := eventRoutingImpactMatches(ctx, event, group.active)
		if err != nil {
			return err
		}
		after, afterReasons, err := eventRoutingImpactMatches(ctx, event, group.proposed)
		if err != nil {
			return err
		}
		result.ActiveMatchCount += before
		result.ProposedMatchCount += after
		if before == after {
			continue
		}
		reasons, totals, structuralReason := afterReasons, losses, "subscription_removed"
		if before < after {
			reasons, totals, structuralReason = beforeReasons, gains, "subscription_added"
		}
		if len(reasons) == 0 {
			reasons = []string{structuralReason}
		}
		for _, reason := range reasons {
			totals[reason] = true
		}
		changes = append(changes, api.EventRoutingImpactChange{
			Source: group.source, Type: group.typ, ActiveMatches: before, ProposedMatches: after, Reasons: reasons,
		})
	}
	if len(gains) > 0 {
		result.GainedEventCount++
		for reason := range gains {
			result.GainReasons[reason]++
		}
	}
	if len(losses) > 0 {
		result.LostEventCount++
		for reason := range losses {
			result.LossReasons[reason]++
		}
	}
	if len(changes) > 0 && len(result.Examples) < api.EventRoutingImpactExampleMax {
		result.Examples = append(result.Examples, api.EventRoutingImpactExample{EventID: event.ID, EventSource: event.Source, EventType: event.Type, AcceptedAt: acceptedAt, Changes: changes})
	}
	return nil
}

func eventRoutingImpactMatches(ctx context.Context, event eventcontract.Envelope, subscriptions []eventcontract.Subscription) (int, []string, error) {
	matched := 0
	var reasons []string
	for _, sub := range subscriptions {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		reason, err := sub.ExplainMatch(event)
		if err != nil {
			return 0, nil, fmt.Errorf("match retained event: %w", err)
		}
		switch reason {
		case eventcontract.MatchReasonWouldDeliver:
			matched++
		case eventcontract.MatchReasonTenantMismatch:
			return 0, nil, errors.New("retained event tenant mismatch")
		default:
			reasons = append(reasons, string(reason))
		}
	}
	slices.Sort(reasons)
	return matched, slices.Compact(reasons), nil
}

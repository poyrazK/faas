package state

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrNotificationChannelLimit is returned when a create would exceed the
// account's channel cap.
var ErrNotificationChannelLimit = errors.New("state: notification channel limit reached")

// channelInUseMaxRules bounds the rules a refused delete names.
const channelInUseMaxRules = 20

// ChannelRule names an alert rule in a refused channel delete.
type ChannelRule struct {
	ID, Name string
}

// NotificationChannelInUseError refuses deleting a channel that is the only
// destination of these rules: they have no webhook and no other channel, so
// they would fire into nothing (ADR-20261029203000). Releases names the
// release approval policies and pending scheduled releases it is the last
// channel of, which would then wait, start or be blocked unannounced
// (ADR-20261020085706 amendment 7). Each list is at most channelInUseMaxRules
// long.
type NotificationChannelInUseError struct {
	Rules    []ChannelRule
	Releases []string
}

func (e *NotificationChannelInUseError) Error() string {
	return fmt.Sprintf("state: notification channel is the only destination of %d alert rule(s) and %d release notice(s)", len(e.Rules), len(e.Releases))
}

// ReleaseApprovalPolicyChannelUse names an approval policy in a refused
// channel delete.
func ReleaseApprovalPolicyChannelUse(appSlug string) string {
	return "the release approval policy of " + appSlug
}

// ScheduledReleaseChannelUse names a pending schedule in a refused channel
// delete.
func ScheduledReleaseChannelUse(appSlug string, revision int) string {
	return fmt.Sprintf("the scheduled release v%d of %s", revision, appSlug)
}

// NotificationChannel is an alert destination (ADR-749). TargetSealed holds
// the sealed Slack URL or PagerDuty routing key; TargetHint is a short,
// non-secret label (the Slack workspace path prefix, the key's last four
// characters) so a customer can tell channels apart.
type NotificationChannel struct {
	ID                       string
	AccountID                string
	Name                     string
	Kind                     string
	TargetSealed             []byte
	TargetHint               string
	PagerDutyRegion          string
	Email                    string
	LastDeliveredAt          time.Time
	LastError                string
	LastErrorAt              time.Time
	CreatedAt                time.Time
	pagerDutyRouteGeneration int64
}

// NotificationChannelStore is implemented by PgStore and MemStore; optional
// on Store so older fakes keep compiling.
type NotificationChannelStore interface {
	CreateNotificationChannel(ctx context.Context, in NotificationChannel, maxPerAccount int) (NotificationChannel, error)
	ListNotificationChannels(ctx context.Context, accountID string) ([]NotificationChannel, error)
	GetNotificationChannel(ctx context.Context, accountID, id string) (NotificationChannel, error)
	// DeleteNotificationChannel returns *NotificationChannelInUseError, and
	// deletes nothing, while the channel is a rule's only destination.
	DeleteNotificationChannel(ctx context.Context, accountID, id string) error
	// RecordNotificationChannelDelivery stores the latest outcome; an empty
	// errMsg is a success.
	RecordNotificationChannelDelivery(ctx context.Context, id string, at time.Time, errMsg string) error
}

// UpdateNotificationChannelParams is a channel update: nil keeps a field.
// TargetSealed and TargetHint change together.
type UpdateNotificationChannelParams struct {
	Name            *string
	TargetSealed    []byte
	TargetHint      *string
	PagerDutyRegion *string
}

// PagerDutyOpenIncidentsError lists incidents whose terminal event still uses
// the current integration.
type PagerDutyOpenIncidentsError struct {
	Rules []string
}

func (*PagerDutyOpenIncidentsError) Error() string {
	return "state: PagerDuty channel has open or resolving incidents"
}

// NotificationChannelUpdateStore renames a channel or replaces its sealed
// destination (ADR-20261104142830). Optional on Store; callers type-assert.
// ErrNotFound when the account has no such channel, ErrConflict when the
// name is taken.
type NotificationChannelUpdateStore interface {
	UpdateNotificationChannel(ctx context.Context, accountID, id string, p UpdateNotificationChannelParams) (NotificationChannel, error)
}

func (s *PgStore) UpdateNotificationChannel(ctx context.Context, accountID, id string, p UpdateNotificationChannelParams) (NotificationChannel, error) {
	acct, key, err := channelKeys(accountID, id)
	if err != nil {
		return NotificationChannel{}, err
	}
	text := func(v *string) pgtype.Text {
		if v == nil {
			return pgtype.Text{}
		}
		return pgtype.Text{String: *v, Valid: true}
	}
	params := sqlc.UpdateNotificationChannelParams{
		Name: text(p.Name), TargetSealed: p.TargetSealed, TargetHint: text(p.TargetHint),
		PagerdutyRegion: text(p.PagerDutyRegion), AccountID: acct, ID: key,
	}
	q := sqlc.New()
	if p.TargetSealed == nil && p.PagerDutyRegion == nil {
		row, err := q.UpdateNotificationChannel(ctx, s.pool, params)
		return channelFromRow(row), mapErr(err)
	}
	var updated NotificationChannel
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		kind, err := q.LockNotificationChannel(ctx, tx, sqlc.LockNotificationChannelParams{AccountID: acct, ID: key})
		if err != nil {
			return mapErr(err)
		}
		if kind == "pagerduty" {
			rules, err := pagerDutyChannelIncidents(ctx, tx, acct, key, false)
			if err != nil {
				return err
			}
			if len(rules) != 0 {
				return &PagerDutyOpenIncidentsError{Rules: formatChannelRules(rules)}
			}
		}
		row, err := q.UpdateNotificationChannel(ctx, tx, params)
		if err == nil {
			updated = channelFromRow(row)
		}
		return mapErr(err)
	})
	return updated, err
}

func pagerDutyChannelIncidents(ctx context.Context, tx pgx.Tx, accountID, channelID pgtype.UUID, deleting bool) ([]ChannelRule, error) {
	rows, err := sqlc.New().ListPagerDutyChannelIncidents(ctx, tx, sqlc.ListPagerDutyChannelIncidentsParams{
		AccountID: accountID, ChannelID: channelID, Deleting: deleting, MaxRows: channelInUseMaxRules,
	})
	if err != nil {
		return nil, err
	}
	rules := make([]ChannelRule, 0, len(rows))
	for _, row := range rows {
		rules = append(rules, ChannelRule{ID: row.ID, Name: row.Name})
	}
	return rules, nil
}

func formatChannelRules(rules []ChannelRule) []string {
	names := make([]string, 0, len(rules))
	for _, rule := range rules {
		names = append(names, rule.Name+" ("+rule.ID+")")
	}
	return names
}

func (m *MemStore) UpdateNotificationChannel(_ context.Context, accountID, id string, p UpdateNotificationChannelParams) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	chans := m.notificationChannels[accountID]
	for i, c := range chans {
		if c.ID != id {
			continue
		}
		routeChanged := c.Kind == "pagerduty" && (p.TargetSealed != nil && !bytes.Equal(p.TargetSealed, c.TargetSealed) ||
			p.PagerDutyRegion != nil && *p.PagerDutyRegion != c.PagerDutyRegion)
		if c.Kind == "pagerduty" && (p.TargetSealed != nil || p.PagerDutyRegion != nil) {
			if rules := m.pagerDutyChannelIncidentsLocked(accountID, id, false); len(rules) != 0 {
				return NotificationChannel{}, &PagerDutyOpenIncidentsError{Rules: formatChannelRules(rules)}
			}
		}
		if p.Name != nil {
			for _, other := range chans {
				if other.ID != id && other.Name == *p.Name {
					return NotificationChannel{}, ErrConflict
				}
			}
			c.Name = *p.Name
		}
		if p.TargetSealed != nil {
			c.TargetSealed, c.LastError, c.LastErrorAt = p.TargetSealed, "", time.Time{}
		}
		if p.TargetHint != nil {
			c.TargetHint = *p.TargetHint
		}
		if p.PagerDutyRegion != nil {
			c.PagerDutyRegion = *p.PagerDutyRegion
		}
		if routeChanged {
			c.pagerDutyRouteGeneration++
			for episodeID, episode := range m.alertEpisodes {
				if episode.AccountID == accountID && episode.ResolvedAt == nil {
					i := slices.Index(episode.deliveredPagerDutyChannelIDs, id)
					if i >= 0 {
						episode.deliveredPagerDutyChannelIDs = slices.Delete(episode.deliveredPagerDutyChannelIDs, i, i+1)
					}
					delete(episode.unsettledPagerDutyFires, id)
					m.putAlertEpisodeLocked(episodeID, episode)
				}
			}
		}
		chans[i] = c
		return c, nil
	}
	return NotificationChannel{}, ErrNotFound
}

var (
	_ NotificationChannelUpdateStore = (*PgStore)(nil)
	_ NotificationChannelUpdateStore = (*MemStore)(nil)
)

func channelFromRow(row sqlc.NotificationChannel) NotificationChannel {
	return NotificationChannel{
		ID: uuid.UUID(row.ID.Bytes).String(), AccountID: uuid.UUID(row.AccountID.Bytes).String(),
		Name: row.Name, Kind: row.Kind, TargetSealed: row.TargetSealed, TargetHint: row.TargetHint,
		PagerDutyRegion: row.PagerdutyRegion.String, Email: row.Email.String,
		LastDeliveredAt: row.LastDeliveredAt.Time, LastError: row.LastError.String, LastErrorAt: row.LastErrorAt.Time,
		CreatedAt:                row.CreatedAt.Time,
		pagerDutyRouteGeneration: row.PagerdutyRouteGeneration,
	}
}

func optText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

func channelKeys(accountID, id string) (pgtype.UUID, pgtype.UUID, error) {
	acct, err := alertPgUUID(accountID)
	if err != nil || !acct.Valid {
		return pgtype.UUID{}, pgtype.UUID{}, ErrInvalidArgument
	}
	key, err := alertPgUUID(id)
	if err != nil || !key.Valid {
		return pgtype.UUID{}, pgtype.UUID{}, ErrNotFound
	}
	return acct, key, nil
}

// CreateNotificationChannel inserts a channel; the cap is part of the insert.
func (s *PgStore) CreateNotificationChannel(ctx context.Context, in NotificationChannel, maxPerAccount int) (NotificationChannel, error) {
	acct, err := alertPgUUID(in.AccountID)
	if err != nil || !acct.Valid {
		return NotificationChannel{}, ErrInvalidArgument
	}
	row, err := sqlc.New().InsertNotificationChannel(ctx, s.pool, sqlc.InsertNotificationChannelParams{
		AccountID: acct, Name: in.Name, Kind: in.Kind, TargetSealed: in.TargetSealed, TargetHint: in.TargetHint,
		PagerdutyRegion: optText(in.PagerDutyRegion), Email: optText(in.Email), MaxPerAccount: int32(maxPerAccount), //nolint:gosec // limits.go bound
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return NotificationChannel{}, ErrNotificationChannelLimit
	}
	if err != nil {
		return NotificationChannel{}, fmt.Errorf("state: create notification channel %q: %w", in.Name, mapErr(err))
	}
	return channelFromRow(row), nil
}

// ListNotificationChannels returns an account's channels in name order.
func (s *PgStore) ListNotificationChannels(ctx context.Context, accountID string) ([]NotificationChannel, error) {
	acct, err := alertPgUUID(accountID)
	if err != nil || !acct.Valid {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListNotificationChannels(ctx, s.pool, acct)
	if err != nil {
		return nil, fmt.Errorf("state: list notification channels: %w", err)
	}
	out := make([]NotificationChannel, 0, len(rows))
	for _, row := range rows {
		out = append(out, channelFromRow(row))
	}
	return out, nil
}

// GetNotificationChannel returns one channel scoped to its account.
func (s *PgStore) GetNotificationChannel(ctx context.Context, accountID, id string) (NotificationChannel, error) {
	acct, key, err := channelKeys(accountID, id)
	if err != nil {
		return NotificationChannel{}, err
	}
	row, err := sqlc.New().GetNotificationChannel(ctx, s.pool, sqlc.GetNotificationChannelParams{AccountID: acct, ID: key})
	if err != nil {
		return NotificationChannel{}, mapErr(err)
	}
	return channelFromRow(row), nil
}

// DeleteNotificationChannel removes one channel; ErrNotFound when absent.
func (s *PgStore) DeleteNotificationChannel(ctx context.Context, accountID, id string) error {
	acct, key, err := channelKeys(accountID, id)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		kind, err := q.LockNotificationChannel(ctx, tx, sqlc.LockNotificationChannelParams{AccountID: acct, ID: key})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("state: lock notification channel %s: %w", id, err)
		}
		if kind == "pagerduty" {
			rules, err := pagerDutyChannelIncidents(ctx, tx, acct, key, true)
			if err != nil {
				return err
			}
			if len(rules) != 0 {
				return &PagerDutyOpenIncidentsError{Rules: formatChannelRules(rules)}
			}
		}
		rows, err := q.ListRulesOnlyNotifyingChannel(ctx, tx, sqlc.ListRulesOnlyNotifyingChannelParams{ChannelID: key, AccountID: acct, MaxRows: channelInUseMaxRules})
		if err != nil {
			return fmt.Errorf("state: rules notifying channel %s: %w", id, err)
		}
		inUse := &NotificationChannelInUseError{}
		for _, row := range rows {
			inUse.Rules = append(inUse.Rules, ChannelRule{ID: row.ID, Name: row.Name})
		}
		policies, err := q.ListReleaseApprovalPoliciesOnlyNotifyingChannel(ctx, tx, sqlc.ListReleaseApprovalPoliciesOnlyNotifyingChannelParams{ChannelID: key, MaxRows: channelInUseMaxRules})
		if err != nil {
			return fmt.Errorf("state: approval policies notifying channel %s: %w", id, err)
		}
		for _, slug := range policies {
			inUse.Releases = append(inUse.Releases, ReleaseApprovalPolicyChannelUse(slug))
		}
		schedules, err := q.ListScheduledReleasesOnlyNotifyingChannel(ctx, tx, sqlc.ListScheduledReleasesOnlyNotifyingChannelParams{ChannelID: key, MaxRows: channelInUseMaxRules})
		if err != nil {
			return fmt.Errorf("state: scheduled releases notifying channel %s: %w", id, err)
		}
		for _, row := range schedules {
			inUse.Releases = append(inUse.Releases, ScheduledReleaseChannelUse(row.Slug, int(row.Revision)))
		}
		if len(inUse.Rules) > 0 || len(inUse.Releases) > 0 {
			return inUse
		}
		if _, err := q.DeleteNotificationChannel(ctx, tx, sqlc.DeleteNotificationChannelParams{AccountID: acct, ID: key}); err != nil {
			return fmt.Errorf("state: delete notification channel %s: %w", id, err)
		}
		return nil
	})
}

// RecordNotificationChannelDelivery stores the latest delivery outcome.
func (s *PgStore) RecordNotificationChannelDelivery(ctx context.Context, id string, at time.Time, errMsg string) error {
	key, err := alertPgUUID(id)
	if err != nil || !key.Valid {
		return ErrInvalidArgument
	}
	if err := sqlc.New().RecordNotificationChannelDelivery(ctx, s.pool, sqlc.RecordNotificationChannelDeliveryParams{
		Err: optText(errMsg), At: pgtype.Timestamptz{Time: at.UTC(), Valid: true}, ID: key,
	}); err != nil {
		return fmt.Errorf("state: record notification channel delivery %s: %w", id, err)
	}
	return nil
}

// CreateNotificationChannel mirrors PgStore.
func (m *MemStore) CreateNotificationChannel(_ context.Context, in NotificationChannel, maxPerAccount int) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.notificationChannels == nil {
		m.notificationChannels = map[string][]NotificationChannel{}
	}
	existing := m.notificationChannels[in.AccountID]
	if len(existing) >= maxPerAccount {
		return NotificationChannel{}, ErrNotificationChannelLimit
	}
	for _, c := range existing {
		if c.Name == in.Name {
			return NotificationChannel{}, ErrConflict
		}
	}
	in.ID, in.CreatedAt = uuid.NewString(), time.Now().UTC()
	m.notificationChannels[in.AccountID] = append(existing, in)
	return in, nil
}

// ListNotificationChannels mirrors PgStore.
func (m *MemStore) ListNotificationChannels(_ context.Context, accountID string) ([]NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]NotificationChannel(nil), m.notificationChannels[accountID]...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// GetNotificationChannel mirrors PgStore.
func (m *MemStore) GetNotificationChannel(_ context.Context, accountID, id string) (NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.notificationChannels[accountID] {
		if c.ID == id {
			return c, nil
		}
	}
	return NotificationChannel{}, ErrNotFound
}

// DeleteNotificationChannel mirrors PgStore.
func (m *MemStore) DeleteNotificationChannel(_ context.Context, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	chans := m.notificationChannels[accountID]
	for i, c := range chans {
		if c.ID != id {
			continue
		}
		if c.Kind == "pagerduty" {
			if rules := m.pagerDutyChannelIncidentsLocked(accountID, id, true); len(rules) != 0 {
				return &PagerDutyOpenIncidentsError{Rules: formatChannelRules(rules)}
			}
		}
		if inUse := m.rulesOnlyNotifying(accountID, id); inUse != nil {
			return inUse
		}
		m.notificationChannels[accountID] = append(chans[:i:i], chans[i+1:]...)
		m.clearAlertChannelResolveRetriesLocked(func(k alertChannelRetryKey) bool { return k.channel == id })
		m.clearAlertChannelStandDownsLocked(func(k alertChannelRetryKey) bool { return k.channel == id })
		return nil
	}
	return ErrNotFound
}

func (m *MemStore) pagerDutyChannelIncidentsLocked(accountID, channelID string, deleting bool) []ChannelRule {
	byID := make(map[string]string)
	for id, rule := range m.alertRules {
		if rule.AccountID != accountID {
			continue
		}
		_, retry := m.alertChannelResolveRetries[alertChannelRetryKey{id, channelID}]
		if retry || api.IsAnomalyAlertComparison(string(rule.Comparison)) && slices.Contains(m.alertRuleChannels[id], channelID) &&
			(rule.Enabled && rule.State == AlertStateFiring || m.alertRuleEpisodeOpenLocked(id)) {
			byID[id] = rule.Name
		}
	}
	for key, standDown := range m.alertChannelStandDowns {
		if key.channel == channelID && standDown.AccountID == accountID &&
			(deleting || standDown.PagerDutyTargetSealed == nil) {
			byID[key.rule] = standDown.RuleName
		}
	}
	rules := make([]ChannelRule, 0, len(byID))
	for id, name := range byID {
		rules = append(rules, ChannelRule{ID: id, Name: name})
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Name != rules[j].Name {
			return rules[i].Name < rules[j].Name
		}
		return rules[i].ID < rules[j].ID
	})
	return rules[:min(len(rules), channelInUseMaxRules)]
}

// rulesOnlyNotifying mirrors ListRulesOnlyNotifyingChannel; m.mu is held.
func (m *MemStore) rulesOnlyNotifying(accountID, channelID string) *NotificationChannelInUseError {
	live := map[string]bool{}
	for _, c := range m.notificationChannels[accountID] {
		live[c.ID] = true
	}
	var rules []ChannelRule
	for _, r := range m.alertRules {
		if r.AccountID != accountID || r.WebhookURL != "" {
			continue
		}
		var bound []string
		for _, ch := range m.alertRuleChannels[r.ID] {
			if live[ch] {
				bound = append(bound, ch)
			}
		}
		if len(bound) == 1 && bound[0] == channelID {
			rules = append(rules, ChannelRule{ID: r.ID, Name: r.Name})
		}
	}
	releases := m.releaseNoticesOnlyNotifying(accountID, channelID)
	if len(rules) == 0 && len(releases) == 0 {
		return nil
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Name != rules[j].Name {
			return rules[i].Name < rules[j].Name
		}
		return rules[i].ID < rules[j].ID
	})
	return &NotificationChannelInUseError{Rules: rules[:min(len(rules), channelInUseMaxRules)], Releases: releases}
}

// releaseNoticesOnlyNotifying mirrors ListReleaseApprovalPoliciesOnlyNotifyingChannel
// and ListScheduledReleasesOnlyNotifyingChannel; m.mu is held.
func (m *MemStore) releaseNoticesOnlyNotifying(accountID, channelID string) []string {
	others := map[string]bool{}
	for _, c := range m.notificationChannels[accountID] {
		if c.ID != channelID && c.Kind != "pagerduty" {
			others[c.ID] = true
		}
	}
	lastChannel := func(ids []string) bool {
		named := false
		for _, id := range ids {
			if others[id] {
				return false
			}
			named = named || id == channelID
		}
		return named
	}
	var policies []string
	for _, p := range m.releaseApprovalPolicies {
		if lastChannel(p.NotifyChannelIDs) {
			policies = append(policies, m.apps[p.AppID].Slug)
		}
	}
	sort.Strings(policies)
	type pending struct {
		sr   ScheduledRelease
		slug string
	}
	var schedules []pending
	for _, sr := range m.scheduledReleases {
		if sr.State == ScheduledReleasePending && lastChannel(sr.NotifyChannelIDs) {
			schedules = append(schedules, pending{sr: sr, slug: m.apps[sr.AppID].Slug})
		}
	}
	sort.Slice(schedules, func(i, j int) bool {
		if !schedules[i].sr.ReleaseAt.Equal(schedules[j].sr.ReleaseAt) {
			return schedules[i].sr.ReleaseAt.Before(schedules[j].sr.ReleaseAt)
		}
		return schedules[i].sr.ID < schedules[j].sr.ID
	})
	out := make([]string, 0, len(policies)+len(schedules))
	for _, slug := range policies[:min(len(policies), channelInUseMaxRules)] {
		out = append(out, ReleaseApprovalPolicyChannelUse(slug))
	}
	for _, s := range schedules[:min(len(schedules), channelInUseMaxRules)] {
		out = append(out, ScheduledReleaseChannelUse(s.slug, int(s.sr.Revision)))
	}
	return out
}

// RecordNotificationChannelDelivery mirrors PgStore.
func (m *MemStore) RecordNotificationChannelDelivery(_ context.Context, id string, at time.Time, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for acct, chans := range m.notificationChannels {
		for i, c := range chans {
			if c.ID != id {
				continue
			}
			if errMsg == "" {
				c.LastDeliveredAt = at.UTC()
			} else {
				c.LastError, c.LastErrorAt = truncateRunes(errMsg, 256), at.UTC()
			}
			m.notificationChannels[acct][i] = c
			return nil
		}
	}
	return nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var (
	_ NotificationChannelStore = (*PgStore)(nil)
	_ NotificationChannelStore = (*MemStore)(nil)
)

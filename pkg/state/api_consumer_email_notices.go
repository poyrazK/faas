package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// Consumer email notices (ADR-20261209184217 §5). apid queues one notice per
// consumer for each breaking production deploy of an app whose seller turned
// consumer email on, then folds a consumer's pending notices into at most one
// email a UTC day.

// APIConsumerEmailNoticeContractBreaking is a breaking production deploy.
const APIConsumerEmailNoticeContractBreaking = "contract_breaking"

// APIConsumerEmailNotice is one thing to tell one consumer.
type APIConsumerEmailNotice struct {
	ID           string
	AccountID    string
	AppID        string
	ConsumerID   string
	DeploymentID string
	Kind         string
	// Tools are the tools the deploy broke or removed; empty when only
	// resources, prompts or capabilities changed.
	Tools     []string
	Status    string // pending, sent or skipped
	MessageID string
	CreatedAt time.Time
	DoneAt    *time.Time
}

// APIConsumerEmailDigest is a consumer's pending notices for one app,
// claimed for one email to Email, the consumer's newest verified address.
type APIConsumerEmailDigest struct {
	AccountID, AppID, ConsumerID, Email string
	Notices                             []APIConsumerEmailNotice
}

// APIConsumerEmailNoticeStore queues, claims and finishes consumer email
// notices. Optional, like the other pricing stores.
type APIConsumerEmailNoticeStore interface {
	// QueueAPIConsumerContractNotices turns up to limit accepted breaking
	// contract checks of apps with consumer email on, accepted since it was
	// turned on, into notices for each active consumer that has a verified
	// address and did not unsubscribe. It returns the checks it handled.
	QueueAPIConsumerContractNotices(ctx context.Context, limit int) (int, error)
	// ClaimAPIConsumerEmailDigests skips the pending notices that can no
	// longer be sent (consumer email off, unsubscribed, no verified
	// address), then claims until now+lease up to limit digests: one per
	// app and consumer that has had no email since dayStart, for apps that
	// sent fewer than perAppDay emails since dayStart.
	ClaimAPIConsumerEmailDigests(ctx context.Context, now, dayStart time.Time, perAppDay, limit int, lease time.Duration) ([]APIConsumerEmailDigest, error)
	// FinishAPIConsumerEmailNotices marks claimed notices sent under
	// messageID, or skipped when messageID is "".
	FinishAPIConsumerEmailNotices(ctx context.Context, ids []string, messageID string, now time.Time) error
	// DeleteAPIConsumerEmailNotices deletes notices finished before before.
	DeleteAPIConsumerEmailNotices(ctx context.Context, before time.Time) (int, error)
}

var (
	_ APIConsumerEmailNoticeStore = (*MemStore)(nil)
	_ APIConsumerEmailNoticeStore = (*PgStore)(nil)
)

// apiConsumerBreakingTools lists the tools a check's changes broke.
func apiConsumerBreakingTools(changes json.RawMessage) []string {
	var list []struct {
		Tool     string `json:"tool"`
		Severity string `json:"severity"`
	}
	_ = json.Unmarshal(changes, &list)
	out := []string{}
	for _, c := range list {
		if c.Severity == "breaking" && c.Tool != "" && !slices.Contains(out, c.Tool) {
			out = append(out, c.Tool)
		}
	}
	sort.Strings(out)
	return capNoticeTools(out)
}

// capNoticeTools keeps the first tools that fit api.ConsumerEmailNoticeMaxTools
// and api.ConsumerEmailNoticeToolsMaxBytes of JSON, so one release that
// breaks many long-named tools cannot fail the notices column's size CHECK
// (and with it every app's queue).
func capNoticeTools(tools []string) []string {
	size := 2 // []
	for i, t := range tools {
		b, _ := json.Marshal(t)
		if i >= api.ConsumerEmailNoticeMaxTools || size+len(b)+1 > api.ConsumerEmailNoticeToolsMaxBytes {
			return tools[:i]
		}
		size += len(b) + 1
	}
	return tools
}

// QueueAPIConsumerContractNotices implements APIConsumerEmailNoticeStore.
func (m *MemStore) QueueAPIConsumerContractNotices(_ context.Context, limit int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	checks := make([]MCPContractCheck, 0)
	for _, c := range m.mcpContractChecks {
		since, on := m.apiConsumerEmailSince[c.AppID]
		if c.Verdict != "breaking" || c.AcceptedAt == nil || m.apiConsumerEmailQueued[c.DeploymentID] || !m.apiConsumerEmail[c.AppID] ||
			!on || c.AcceptedAt.Before(since) {
			continue
		}
		checks = append(checks, c)
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].AcceptedAt.Before(*checks[j].AcceptedAt) })
	if len(checks) > limit {
		checks = checks[:limit]
	}
	if m.apiConsumerEmailQueued == nil {
		m.apiConsumerEmailQueued = map[string]bool{}
	}
	if m.apiConsumerEmailNotices == nil {
		m.apiConsumerEmailNotices = map[string]APIConsumerEmailNotice{}
	}
	now := time.Now().UTC()
	for _, check := range checks {
		tools := apiConsumerBreakingTools(check.Changes)
		for _, c := range m.apiConsumers {
			if c.AppID != check.AppID || !c.Active() || c.EnvironmentID != "" || m.apiConsumerEmailAddressLocked(c.ID) == "" {
				continue
			}
			if _, out := m.apiConsumerEmailOptOuts[apiConsumerEmailOptOutKey{c.AppID, c.ID}]; out {
				continue
			}
			dup := false
			for _, n := range m.apiConsumerEmailNotices {
				dup = dup || (n.ConsumerID == c.ID && n.DeploymentID == check.DeploymentID && n.Kind == APIConsumerEmailNoticeContractBreaking)
			}
			if dup {
				continue
			}
			n := APIConsumerEmailNotice{ID: uuid.NewString(), AccountID: check.AccountID, AppID: check.AppID, ConsumerID: c.ID,
				DeploymentID: check.DeploymentID, Kind: APIConsumerEmailNoticeContractBreaking, Tools: tools, Status: "pending", CreatedAt: now}
			m.apiConsumerEmailNotices[n.ID] = n
		}
		m.apiConsumerEmailQueued[check.DeploymentID] = true
	}
	return len(checks), nil
}

// apiConsumerEmailAddressLocked is the consumer's newest verified address.
func (m *MemStore) apiConsumerEmailAddressLocked(consumerID string) string {
	var best APIConsumerIdentity
	for _, id := range m.apiConsumerIdentities {
		if id.ConsumerID == consumerID && id.EmailVerified && id.Email != "" && (best.ID == "" || id.UpdatedAt.After(best.UpdatedAt)) {
			best = id
		}
	}
	return best.Email
}

// ClaimAPIConsumerEmailDigests implements APIConsumerEmailNoticeStore.
func (m *MemStore) ClaimAPIConsumerEmailDigests(_ context.Context, now, dayStart time.Time, perAppDay, limit int,
	lease time.Duration) ([]APIConsumerEmailDigest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct{ app, consumer string }
	mailedToday := map[key]bool{}
	sentToday := map[string]map[string]bool{}
	for id, n := range m.apiConsumerEmailNotices {
		if n.Status == "pending" {
			c, ok := m.apiConsumers[n.ConsumerID]
			_, out := m.apiConsumerEmailOptOuts[apiConsumerEmailOptOutKey{n.AppID, n.ConsumerID}]
			if !m.apiConsumerEmail[n.AppID] || out || !ok || !c.Active() || m.apiConsumerEmailAddressLocked(n.ConsumerID) == "" {
				done := now
				n.Status, n.DoneAt = "skipped", &done
				m.apiConsumerEmailNotices[id] = n
			}
			continue
		}
		if n.Status == "sent" && !n.DoneAt.Before(dayStart) {
			mailedToday[key{n.AppID, n.ConsumerID}] = true
			if sentToday[n.AppID] == nil {
				sentToday[n.AppID] = map[string]bool{}
			}
			sentToday[n.AppID][n.MessageID] = true
		}
	}
	groups := map[key][]APIConsumerEmailNotice{}
	for _, n := range m.apiConsumerEmailNotices {
		k := key{n.AppID, n.ConsumerID}
		if n.Status != "pending" || mailedToday[k] || m.apiConsumerEmailClaims[n.ID].After(now) {
			continue
		}
		groups[k] = append(groups[k], n)
	}
	keys := make([]key, 0, len(groups))
	for k, ns := range groups {
		sort.Slice(ns, func(i, j int) bool { return ns[i].CreatedAt.Before(ns[j].CreatedAt) })
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return groups[keys[i]][0].CreatedAt.Before(groups[keys[j]][0].CreatedAt) })
	if m.apiConsumerEmailClaims == nil {
		m.apiConsumerEmailClaims = map[string]time.Time{}
	}
	out := []APIConsumerEmailDigest{}
	claimedPerApp := map[string]int{}
	for _, k := range keys {
		if len(out) >= limit {
			break
		}
		if len(sentToday[k.app])+claimedPerApp[k.app] >= perAppDay {
			continue
		}
		ns := groups[k]
		for _, n := range ns {
			m.apiConsumerEmailClaims[n.ID] = now.Add(lease)
		}
		claimedPerApp[k.app]++
		out = append(out, APIConsumerEmailDigest{AccountID: ns[0].AccountID, AppID: k.app, ConsumerID: k.consumer,
			Email: m.apiConsumerEmailAddressLocked(k.consumer), Notices: ns})
	}
	return out, nil
}

// FinishAPIConsumerEmailNotices implements APIConsumerEmailNoticeStore.
func (m *MemStore) FinishAPIConsumerEmailNotices(_ context.Context, ids []string, messageID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		n, ok := m.apiConsumerEmailNotices[id]
		if !ok || n.Status != "pending" {
			continue
		}
		done := now.UTC()
		n.Status, n.MessageID, n.DoneAt = "skipped", "", &done
		if messageID != "" {
			n.Status, n.MessageID = "sent", messageID
		}
		m.apiConsumerEmailNotices[id] = n
		delete(m.apiConsumerEmailClaims, id)
	}
	return nil
}

// DeleteAPIConsumerEmailNotices implements APIConsumerEmailNoticeStore.
func (m *MemStore) DeleteAPIConsumerEmailNotices(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, notice := range m.apiConsumerEmailNotices {
		if notice.DoneAt != nil && notice.DoneAt.Before(before) {
			delete(m.apiConsumerEmailNotices, id)
			n++
		}
	}
	return n, nil
}

// QueueAPIConsumerContractNotices implements APIConsumerEmailNoticeStore.
// SKIP LOCKED lets several apid replicas queue at once.
func (s *PgStore) QueueAPIConsumerContractNotices(ctx context.Context, limit int) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("queue consumer notices: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `select c.deployment_id::text, c.app_id::text, c.account_id::text, c.changes
		from mcp_contract_checks c
		join api_consumer_signup_settings s on s.app_id = c.app_id and s.consumer_email and s.consumer_email_since is not null
		where c.verdict = 'breaking' and c.accepted_at is not null and c.notices_queued_at is null
		  and c.accepted_at >= s.consumer_email_since
		order by c.accepted_at limit $1 for update of c skip locked`, limit)
	if err != nil {
		return 0, fmt.Errorf("queue consumer notices: checks: %w", err)
	}
	var checks []MCPContractCheck
	for rows.Next() {
		var c MCPContractCheck
		if err := rows.Scan(&c.DeploymentID, &c.AppID, &c.AccountID, &c.Changes); err != nil {
			rows.Close()
			return 0, fmt.Errorf("queue consumer notices: scan: %w", err)
		}
		checks = append(checks, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("queue consumer notices: checks: %w", err)
	}
	for _, c := range checks {
		tools, err := json.Marshal(apiConsumerBreakingTools(c.Changes))
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `insert into api_consumer_email_notices (account_id, app_id, consumer_id, deployment_id, kind, tools)
			select $1::uuid, $2::uuid, k.id, $3::uuid, 'contract_breaking', $4::jsonb from api_consumers k
			 where k.app_id = $2::uuid and k.status = 'active' and k.environment_id is null
			   and exists (select 1 from api_consumer_identities i where i.consumer_id = k.id and i.email_verified and i.email <> '')
			   and not exists (select 1 from api_consumer_email_optouts o where o.app_id = k.app_id and o.consumer_id = k.id)
			on conflict (consumer_id, deployment_id, kind) do nothing`, c.AccountID, c.AppID, c.DeploymentID, tools); err != nil {
			return 0, fmt.Errorf("queue consumer notices: insert: %w", err)
		}
		if _, err := tx.Exec(ctx, `update mcp_contract_checks set notices_queued_at = now() where deployment_id = $1::uuid`,
			c.DeploymentID); err != nil {
			return 0, fmt.Errorf("queue consumer notices: mark: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("queue consumer notices: commit: %w", err)
	}
	return len(checks), nil
}

const apiConsumerEmailNoticeCols = `id::text, account_id::text, app_id::text, consumer_id::text, deployment_id::text, kind, tools, status,
	coalesce(message_id, ''), created_at, done_at`

func scanAPIConsumerEmailNotice(row pgx.Row) (APIConsumerEmailNotice, error) {
	var n APIConsumerEmailNotice
	var tools []byte
	if err := row.Scan(&n.ID, &n.AccountID, &n.AppID, &n.ConsumerID, &n.DeploymentID, &n.Kind, &tools, &n.Status, &n.MessageID,
		&n.CreatedAt, &n.DoneAt); err != nil {
		return APIConsumerEmailNotice{}, err
	}
	if err := json.Unmarshal(tools, &n.Tools); err != nil {
		return APIConsumerEmailNotice{}, err
	}
	n.CreatedAt = n.CreatedAt.UTC()
	return n, nil
}

// ClaimAPIConsumerEmailDigests implements APIConsumerEmailNoticeStore.
// Replicas claiming at once may together pass perAppDay by the emails in
// flight; the cap is a safety limit, not a quota.
func (s *PgStore) ClaimAPIConsumerEmailDigests(ctx context.Context, now, dayStart time.Time, perAppDay, limit int,
	lease time.Duration) ([]APIConsumerEmailDigest, error) {
	if _, err := s.pool.Exec(ctx, `update api_consumer_email_notices n set status = 'skipped', done_at = $1, claim_until = null
		where n.status = 'pending' and (
		  not exists (select 1 from api_consumer_signup_settings s where s.app_id = n.app_id and s.consumer_email)
		  or exists (select 1 from api_consumer_email_optouts o where o.app_id = n.app_id and o.consumer_id = n.consumer_id)
		  or not exists (select 1 from api_consumers k where k.id = n.consumer_id and k.status = 'active')
		  or not exists (select 1 from api_consumer_identities i where i.consumer_id = n.consumer_id and i.email_verified and i.email <> ''))`,
		now); err != nil {
		return nil, fmt.Errorf("claim consumer email: skip: %w", err)
	}
	rows, err := s.pool.Query(ctx, `with sent as (
		  select app_id, count(distinct message_id) as emails from api_consumer_email_notices
		   where status = 'sent' and done_at >= $2 group by app_id)
		select n.app_id::text, n.consumer_id::text, coalesce(sent.emails, 0) from api_consumer_email_notices n
		  left join sent on sent.app_id = n.app_id
		 where n.status = 'pending' and (n.claim_until is null or n.claim_until <= $1) and coalesce(sent.emails, 0) < $3
		   and not exists (select 1 from api_consumer_email_notices d where d.app_id = n.app_id and d.consumer_id = n.consumer_id
		                     and d.status = 'sent' and d.done_at >= $2)
		 group by n.app_id, n.consumer_id, sent.emails order by min(n.created_at) limit $4`, now, dayStart, perAppDay, limit)
	if err != nil {
		return nil, fmt.Errorf("claim consumer email: candidates: %w", err)
	}
	type key struct{ app, consumer string }
	var keys []key
	emails := map[string]int{}
	for rows.Next() {
		var k key
		var sent int
		if err := rows.Scan(&k.app, &k.consumer, &sent); err != nil {
			rows.Close()
			return nil, fmt.Errorf("claim consumer email: scan: %w", err)
		}
		if _, seen := emails[k.app]; !seen {
			emails[k.app] = sent
		}
		if emails[k.app] >= perAppDay {
			continue
		}
		emails[k.app]++
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim consumer email: candidates: %w", err)
	}
	out := []APIConsumerEmailDigest{}
	for _, k := range keys {
		d, err := s.claimAPIConsumerEmailDigest(ctx, k.app, k.consumer, now, lease)
		if err != nil {
			return nil, err
		}
		if len(d.Notices) > 0 && d.Email != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *PgStore) claimAPIConsumerEmailDigest(ctx context.Context, appID, consumerID string, now time.Time,
	lease time.Duration) (APIConsumerEmailDigest, error) {
	d := APIConsumerEmailDigest{AppID: appID, ConsumerID: consumerID}
	err := s.pool.QueryRow(ctx, `select email from api_consumer_identities where consumer_id = $1::uuid and email_verified and email <> ''
		order by updated_at desc limit 1`, consumerID).Scan(&d.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return d, fmt.Errorf("claim consumer email: address: %w", err)
	}
	rows, err := s.pool.Query(ctx, `update api_consumer_email_notices set claim_until = $3
		where id in (select id from api_consumer_email_notices
		              where app_id = $1::uuid and consumer_id = $2::uuid and status = 'pending'
		                and (claim_until is null or claim_until <= $4) for update skip locked)
		returning `+apiConsumerEmailNoticeCols, appID, consumerID, now.Add(lease), now)
	if err != nil {
		return d, fmt.Errorf("claim consumer email: claim: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanAPIConsumerEmailNotice(rows)
		if err != nil {
			return d, fmt.Errorf("claim consumer email: scan notice: %w", err)
		}
		d.AccountID = n.AccountID
		d.Notices = append(d.Notices, n)
	}
	if err := rows.Err(); err != nil {
		return d, fmt.Errorf("claim consumer email: claim: %w", err)
	}
	sort.Slice(d.Notices, func(i, j int) bool { return d.Notices[i].CreatedAt.Before(d.Notices[j].CreatedAt) })
	return d, nil
}

// FinishAPIConsumerEmailNotices implements APIConsumerEmailNoticeStore.
func (s *PgStore) FinishAPIConsumerEmailNotices(ctx context.Context, ids []string, messageID string, now time.Time) error {
	status := "skipped"
	if messageID != "" {
		status = "sent"
	}
	if _, err := s.pool.Exec(ctx, `update api_consumer_email_notices set status = $2, message_id = nullif($3, ''), done_at = $4,
		claim_until = null where id = any($1::uuid[]) and status = 'pending'`, ids, status, messageID, now); err != nil {
		return fmt.Errorf("finish consumer email notices: %w", err)
	}
	return nil
}

// DeleteAPIConsumerEmailNotices implements APIConsumerEmailNoticeStore.
func (s *PgStore) DeleteAPIConsumerEmailNotices(ctx context.Context, before time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `delete from api_consumer_email_notices where status <> 'pending' and done_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("delete consumer email notices: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

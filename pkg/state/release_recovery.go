package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

var ErrReleaseRecoveryValidationTargetLocked = errors.New("the success target is locked for this saved fix validation")
var ErrReleaseRecoveryValidationWindowLocked = errors.New("the comparison window is locked for this saved fix validation")

// ReleaseRecoveryTargetChange sets or removes a target. A nil change preserves it.
type ReleaseRecoveryTargetChange struct {
	Target *api.ReleaseRecoveryValidationTarget
}

type ReleaseRecoveryFixSettings struct {
	Target     *ReleaseRecoveryTargetChange
	WindowDays int // Zero preserves the window already set for this activation.
}

// ReleaseRecoveryStore stores tracking metadata beside the fixed cohort and
// measures only accounts in that cohort.
type ReleaseRecoveryStore interface {
	SavedAccountCohortStore
	SetReleaseRecoveryFix(ctx context.Context, environmentID, reviewID, cohortID string, fix api.ProjectReleaseActivation, settings *ReleaseRecoveryFixSettings) (SavedAccountCohort, error)
	CountReleaseRecovery(ctx context.Context, match AnalyticsMatch, reviewID, cohortID string) (available, recovered int, err error)
	ListReleaseRecoveryAccounts(ctx context.Context, query ReleaseRecoveryAccountQuery) ([]ReleaseRecoveryAccount, int, error)
	GetReleaseRecoveryCloseout(ctx context.Context, environmentID, cohortID, fixID string) (ReleaseRecoveryCloseout, error)
	ListReleaseRecoveryMembers(ctx context.Context, environmentID, reviewID, cohortID string) (map[string]struct{}, error)
	SaveReleaseRecoveryValidation(ctx context.Context, environmentID, reviewID, cohortID, fixID string, windowDays int, snapshot json.RawMessage) (json.RawMessage, error)
	ReleaseRecoveryValidationUnavailable(ctx context.Context, environmentID, cohortID, fixID string) (string, error)
}

type ReleaseRecoveryAccountQuery struct {
	Match                     AnalyticsMatch
	ReviewID, CohortID, FixID string
	After                     string
	Recovered                 bool
	Limit                     int
}

type ReleaseRecoveryAccount struct {
	CustomerID  string     `json:"customer_id"`
	Name        string     `json:"name,omitempty"`
	ExternalRef string     `json:"external_ref,omitempty"`
	RecoveredAt *time.Time `json:"recovered_at,omitempty"`
}

func (s *PgStore) SetReleaseRecoveryFix(ctx context.Context, environmentID, reviewID, cohortID string, fix api.ProjectReleaseActivation, settings *ReleaseRecoveryFixSettings) (SavedAccountCohort, error) {
	var cohort SavedAccountCohort
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var previousFix string
		if err := tx.QueryRow(ctx, `
SELECT id::text, environment_id::text, name, source, captured_at, accounts, COALESCE(source #>> '{release_recovery,fix,id}', '')
FROM saved_account_cohorts
WHERE environment_id = $1::uuid AND id = $2::uuid AND source->'release_recovery'->>'review_id' = $3::text
FOR UPDATE`, uuidToPgtype(environmentID), uuidToPgtype(cohortID), reviewID).
			Scan(&cohort.ID, &cohort.EnvironmentID, &cohort.Name, &cohort.Source, &cohort.CapturedAt, &cohort.Accounts, &previousFix); err != nil {
			return err
		}
		source, recovery, err := releaseRecoveryMetadata(cohort.Source, reviewID)
		if err != nil {
			return err
		}
		days, reschedule, err := updateReleaseRecoverySettings(recovery, fix.ID, previousFix, settings)
		if err != nil {
			return err
		}
		cohort.Source, err = encodeReleaseRecoveryFix(source, recovery, fix)
		if err != nil {
			return err
		}
		cohortUUID := uuidToPgtype(cohortID)
		if _, err := tx.Exec(ctx, "UPDATE saved_account_cohorts SET source = $2::jsonb WHERE id = $1::uuid", cohortUUID, cohort.Source); err != nil {
			return err
		}
		if reschedule {
			_, err = tx.Exec(ctx, `UPDATE release_recovery_closeouts
SET validation_next_check_at = $3, validation_lease_until = NULL, validation_unavailable = NULL
WHERE cohort_id = $1::uuid AND fix_activation_id = $2::uuid`, cohortUUID, uuidToPgtype(fix.ID), recoveryValidationDueAt(fix.RecordedAt, source["funnel"], days))
		}
		return err
	})
	return cohort, mapErr(err)
}

func updateReleaseRecoverySettings(recovery map[string]json.RawMessage, fixID, previousFix string, settings *ReleaseRecoveryFixSettings) (int, bool, error) {
	windows, err := readRecoveryValidationWindows(recovery)
	if err != nil {
		return 0, false, err
	}
	days := windows[fixID]
	if days == 0 {
		days = api.DefaultReleaseRecoveryValidationDays
	}
	windowChanged := settings != nil && settings.WindowDays != 0 && settings.WindowDays != days
	var validations map[string]json.RawMessage
	if raw := recovery["validations"]; raw != nil {
		if err := json.Unmarshal(raw, &validations); err != nil {
			return 0, false, err
		}
	}
	_, saved := validations[fixID]
	if windowChanged {
		if saved {
			return 0, false, ErrReleaseRecoveryValidationWindowLocked
		}
		days = settings.WindowDays
		if !api.ValidReleaseRecoveryValidationDays(days) {
			return 0, false, ErrInvalidArgument
		}
		if windows == nil {
			windows = make(map[string]int)
		}
		windows[fixID] = days
		var err error
		if recovery["validation_windows"], err = json.Marshal(windows); err != nil {
			return 0, false, err
		}
	}
	if settings != nil && settings.Target != nil {
		change := settings.Target
		targets, err := readRecoveryValidationTargets(recovery)
		if err != nil {
			return 0, false, err
		}
		current, set := targets[fixID]
		changed := (change.Target != nil) != set || (set && change.Target != nil && current != *change.Target)
		if changed {
			if saved {
				return 0, false, ErrReleaseRecoveryValidationTargetLocked
			}
			if change.Target == nil {
				delete(targets, fixID)
			} else {
				if targets == nil {
					targets = make(map[string]api.ReleaseRecoveryValidationTarget)
				}
				targets[fixID] = *change.Target
			}
			var err error
			if len(targets) == 0 {
				delete(recovery, "validation_targets")
			} else if recovery["validation_targets"], err = json.Marshal(targets); err != nil {
				return 0, false, err
			}
		}
	}
	return days, !saved && (windowChanged || (fixID != previousFix && days != api.DefaultReleaseRecoveryValidationDays)), nil
}

func readRecoveryValidationWindows(recovery map[string]json.RawMessage) (map[string]int, error) {
	var windows map[string]int
	if raw := recovery["validation_windows"]; raw != nil {
		if err := json.Unmarshal(raw, &windows); err != nil {
			return nil, err
		}
	}
	return windows, nil
}

func encodeReleaseRecoveryFix(source, recovery map[string]json.RawMessage, fix api.ProjectReleaseActivation) (json.RawMessage, error) {
	var err error
	recovery["fix"], err = json.Marshal(fix)
	if err != nil {
		return nil, err
	}
	source["release_recovery"], err = json.Marshal(recovery)
	if err != nil {
		return nil, err
	}
	return json.Marshal(source)
}

func readRecoveryValidationTargets(recovery map[string]json.RawMessage) (map[string]api.ReleaseRecoveryValidationTarget, error) {
	var targets map[string]api.ReleaseRecoveryValidationTarget
	if raw := recovery["validation_targets"]; raw != nil {
		if err := json.Unmarshal(raw, &targets); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func (s *PgStore) CountReleaseRecovery(ctx context.Context, match AnalyticsMatch, reviewID, cohortID string) (available, recovered int, err error) {
	filter, err := analyticsFilter(match.Properties)
	if err != nil {
		return 0, 0, err
	}
	err = s.pool.QueryRow(ctx, `
SELECT count(m.customer_id), count(completion.at)
FROM saved_account_cohorts c
LEFT JOIN saved_account_cohort_members m ON m.cohort_id = c.id
`+releaseRecoveryCompletionJoin+`
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source->'release_recovery'->>'review_id' = $3::text
GROUP BY c.id`, uuidToPgtype(match.EnvironmentID), uuidToPgtype(cohortID), reviewID, match.Name,
		pgTimestamptzUTC(match.From), pgTimestamptzUTC(match.Until), filter).Scan(&available, &recovered)
	return available, recovered, mapErr(err)
}

const releaseRecoveryCompletionJoin = `LEFT JOIN LATERAL (
    SELECT e.at FROM analytics_events e
    WHERE e.environment_id = c.environment_id AND e.customer_id = m.customer_id
      AND e.name = $4::text AND e.at >= $5::timestamptz AND e.at < $6::timestamptz AND e.properties @> $7::jsonb
    ORDER BY e.at
    LIMIT 1
) completion ON true`

func (s *PgStore) ListReleaseRecoveryAccounts(ctx context.Context, query ReleaseRecoveryAccountQuery) ([]ReleaseRecoveryAccount, int, error) {
	match := query.Match
	filter, err := analyticsFilter(match.Properties)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
WITH cohort AS (
    SELECT id, environment_id FROM saved_account_cohorts
    WHERE environment_id = $1::uuid AND id = $2::uuid
      AND source->'release_recovery'->>'review_id' = $3::text
      AND source #>> '{release_recovery,fix,id}' = $8::text
), matching AS (
    SELECT m.customer_id, completion.at FROM cohort c
    JOIN saved_account_cohort_members m ON m.cohort_id = c.id
    `+releaseRecoveryCompletionJoin+`
    WHERE (completion.at IS NOT NULL) = $9::boolean
), page AS (
    SELECT customer_id, at FROM matching
    WHERE ($10::uuid IS NULL OR customer_id > $10::uuid)
    ORDER BY customer_id
    LIMIT $11::integer
)
SELECT (SELECT count(*) FROM matching), p.customer_id::text, COALESCE(t.name, ''), COALESCE(t.external_ref, ''), p.at
FROM cohort
LEFT JOIN page p ON true
LEFT JOIN platform_tenants t ON t.id = p.customer_id
ORDER BY p.customer_id`, uuidToPgtype(match.EnvironmentID), uuidToPgtype(query.CohortID), query.ReviewID, match.Name,
		pgTimestamptzUTC(match.From), pgTimestamptzUTC(match.Until), filter, query.FixID, query.Recovered,
		uuidToPgtype(query.After), query.Limit)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	var accounts []ReleaseRecoveryAccount
	total := -1
	for rows.Next() {
		var account ReleaseRecoveryAccount
		var id *string
		if err := rows.Scan(&total, &id, &account.Name, &account.ExternalRef, &account.RecoveredAt); err != nil {
			return nil, 0, err
		}
		if id != nil {
			account.CustomerID = *id
			accounts = append(accounts, account)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, mapErr(err)
	}
	if total < 0 {
		return nil, 0, ErrNotFound
	}
	return accounts, total, nil
}

func (m *MemStore) SetReleaseRecoveryFix(_ context.Context, environmentID, reviewID, cohortID string, fix api.ProjectReleaseActivation, settings *ReleaseRecoveryFixSettings) (SavedAccountCohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, source, recovery, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID)
	if err != nil {
		return SavedAccountCohort{}, err
	}
	days, reschedule, err := updateReleaseRecoverySettings(recovery, fix.ID, entry.recoveryFixID, settings)
	if err != nil {
		return SavedAccountCohort{}, err
	}
	entry.cohort.Source, err = encodeReleaseRecoveryFix(source, recovery, fix)
	if err != nil {
		return SavedAccountCohort{}, err
	}
	entry.recoveryFixID = fix.ID
	m.flagEventsLocked().savedAccountCohorts[cohortID] = entry
	m.scheduleReleaseRecoveryCloseoutLocked(cohortID, reviewID, fix, source["funnel"], recovery["validations"], days, reschedule)
	out := entry.cohort
	out.Source = bytes.Clone(out.Source)
	return out, nil
}

func (m *MemStore) CountReleaseRecovery(ctx context.Context, match AnalyticsMatch, reviewID, cohortID string) (available, recovered int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, _, _, err := m.releaseRecoveryCohortLocked(match.EnvironmentID, reviewID, cohortID)
	if err != nil {
		return 0, 0, err
	}
	for id := range entry.members {
		if _, exists := m.platformTenants[id]; exists {
			available++
		}
	}
	matched, err := m.releaseRecoveryCompletionsLocked(ctx, match, entry)
	return available, len(matched), err
}

func (m *MemStore) ListReleaseRecoveryAccounts(ctx context.Context, query ReleaseRecoveryAccountQuery) ([]ReleaseRecoveryAccount, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, _, metadata, err := m.releaseRecoveryCohortLocked(query.Match.EnvironmentID, query.ReviewID, query.CohortID)
	if err != nil {
		return nil, 0, err
	}
	var fix api.ProjectReleaseActivation
	if raw := metadata["fix"]; raw != nil {
		if err := json.Unmarshal(raw, &fix); err != nil {
			return nil, 0, err
		}
	}
	if fix.ID == "" || fix.ID != query.FixID {
		return nil, 0, ErrNotFound
	}
	matched, err := m.releaseRecoveryCompletionsLocked(ctx, query.Match, entry)
	if err != nil {
		return nil, 0, err
	}
	var ids []string
	total := 0
	for id := range entry.members {
		_, recovered := matched[id]
		if _, exists := m.platformTenants[id]; !exists || recovered != query.Recovered {
			continue
		}
		total++
		if id > query.After {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	size := min(query.Limit, len(ids))
	accounts := make([]ReleaseRecoveryAccount, 0, size)
	for _, id := range ids[:size] {
		tenant := m.platformTenants[id]
		account := ReleaseRecoveryAccount{CustomerID: id, Name: tenant.Name, ExternalRef: tenant.ExternalRef}
		if at, ok := matched[id]; ok {
			account.RecoveredAt = &at
		}
		accounts = append(accounts, account)
	}
	return accounts, total, nil
}

func (m *MemStore) releaseRecoveryCompletionsLocked(ctx context.Context, match AnalyticsMatch, entry memSavedAccountCohort) (map[string]time.Time, error) {
	matched := make(map[string]time.Time)
	for _, event := range m.flagEventsLocked().analytics {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, member := entry.members[event.customerID]; !member {
			continue
		}
		first, seen := matched[event.customerID]
		if _, exists := m.platformTenants[event.customerID]; exists && (!seen || event.at.Before(first)) && event.matches(match, false) {
			matched[event.customerID] = event.at
		}
	}
	return matched, nil
}

func (m *MemStore) releaseRecoveryCohortLocked(environmentID, reviewID, cohortID string) (memSavedAccountCohort, map[string]json.RawMessage, map[string]json.RawMessage, error) {
	entry, ok := m.flagEventsLocked().savedAccountCohorts[cohortID]
	if !ok || entry.cohort.EnvironmentID != environmentID {
		return memSavedAccountCohort{}, nil, nil, ErrNotFound
	}
	source, metadata, err := releaseRecoveryMetadata(entry.cohort.Source, reviewID)
	if err != nil {
		return memSavedAccountCohort{}, nil, nil, err
	}
	return entry, source, metadata, err
}

func releaseRecoveryMetadata(rawSource json.RawMessage, reviewID string) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	var source, metadata map[string]json.RawMessage
	if err := json.Unmarshal(rawSource, &source); err != nil {
		return nil, nil, err
	}
	raw, ok := source["release_recovery"]
	if !ok {
		return nil, nil, ErrNotFound
	}
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, nil, err
	}
	var id string
	if raw := metadata["review_id"]; raw != nil {
		if err := json.Unmarshal(raw, &id); err != nil {
			return nil, nil, err
		}
	}
	if id != reviewID {
		return nil, nil, ErrNotFound
	}
	return source, metadata, nil
}

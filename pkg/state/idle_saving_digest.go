package state

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// IdleSavingDigest is meterd's look at a billing subject in one ISO week
// (ADR-20261107122928 amendment 10): how many apps the email listed, 0 when
// none would save enough and nothing was sent, and the sent email's
// unsubscribe token hash.
type IdleSavingDigest struct {
	AppCount               int
	UnsubscribeTokenSHA256 []byte
}

// IdleSavingDigestStore records the weekly idle-savings email and its
// opt-outs. meterd records digests and reads opt-outs; apid writes opt-outs.
// week is the Monday (UTC) the ISO week starts on.
type IdleSavingDigestStore interface {
	// IdleSavingDigestRecorded reports whether the subject's week is
	// recorded.
	IdleSavingDigestRecorded(ctx context.Context, subjectID string, week time.Time) (bool, error)
	// RecordIdleSavingDigest records the week; the first record stands.
	RecordIdleSavingDigest(ctx context.Context, subjectID string, week time.Time, d IdleSavingDigest) error
	// ForgetIdleSavingDigest undoes a week whose email was not sent.
	ForgetIdleSavingDigest(ctx context.Context, subjectID string, week time.Time) error
	// PruneIdleSavingDigests forgets weeks before cutoff and their tokens.
	PruneIdleSavingDigests(ctx context.Context, cutoff time.Time) (int64, error)
	// IdleSavingDigestOptedOut reports whether the subject turned it off.
	IdleSavingDigestOptedOut(ctx context.Context, subjectID string) (bool, error)
	// OptOutIdleSavingDigestByToken turns it off for the subject whose
	// email carried the token; ErrNotFound when no recorded email did.
	OptOutIdleSavingDigestByToken(ctx context.Context, token string) (subjectID string, err error)
	// IdleSavingDigestSubjectByToken is the subject whose email carried the
	// token; ErrNotFound when no recorded email did.
	IdleSavingDigestSubjectByToken(ctx context.Context, token string) (string, error)
	// SetIdleSavingDigestOptOut turns it off (true) or back on (false).
	SetIdleSavingDigestOptOut(ctx context.Context, subjectID string, optOut bool) error
}

var (
	_ IdleSavingDigestStore = (*PgStore)(nil)
	_ IdleSavingDigestStore = (*MemStore)(nil)
)

// IdleSavingDigestTokenHash is the stored form of an unsubscribe token.
func IdleSavingDigestTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// IdleSavingDigestWeek is the Monday 00:00 UTC that starts at's ISO week.
func IdleSavingDigestWeek(at time.Time) time.Time {
	d := at.UTC().Truncate(24 * time.Hour)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

func idleSavingDigestRecord(d IdleSavingDigest) error {
	switch {
	case d.AppCount < 0:
		return ErrInvalidArgument
	case (d.AppCount == 0) != (d.UnsubscribeTokenSHA256 == nil):
		return ErrInvalidArgument
	case d.UnsubscribeTokenSHA256 != nil && len(d.UnsubscribeTokenSHA256) != sha256.Size:
		return ErrInvalidArgument
	}
	return nil
}

// IdleSavingDigestRecorded implements IdleSavingDigestStore.
func (s *PgStore) IdleSavingDigestRecorded(ctx context.Context, subjectID string, week time.Time) (bool, error) {
	id, err := parsePgUUID(subjectID)
	if err != nil {
		return false, ErrInvalidArgument
	}
	ok, err := sqlc.New().IdleSavingDigestRecorded(ctx, s.pool, sqlc.IdleSavingDigestRecordedParams{SubjectID: id, Week: pgtype.Date{Time: IdleSavingDigestWeek(week), Valid: true}})
	if err != nil {
		return false, fmt.Errorf("state: idle saving digest recorded: %w", mapErr(err))
	}
	return ok, nil
}

// RecordIdleSavingDigest implements IdleSavingDigestStore.
func (s *PgStore) RecordIdleSavingDigest(ctx context.Context, subjectID string, week time.Time, d IdleSavingDigest) error {
	id, err := parsePgUUID(subjectID)
	if err != nil {
		return ErrInvalidArgument
	}
	if err := idleSavingDigestRecord(d); err != nil {
		return err
	}
	if err := sqlc.New().RecordIdleSavingDigest(ctx, s.pool, sqlc.RecordIdleSavingDigestParams{SubjectID: id,
		Week: pgtype.Date{Time: IdleSavingDigestWeek(week), Valid: true}, AppCount: int32(d.AppCount), UnsubscribeTokenSha256: d.UnsubscribeTokenSHA256}); err != nil {
		return fmt.Errorf("state: record idle saving digest: %w", mapErr(err))
	}
	return nil
}

// ForgetIdleSavingDigest implements IdleSavingDigestStore.
func (s *PgStore) ForgetIdleSavingDigest(ctx context.Context, subjectID string, week time.Time) error {
	id, err := parsePgUUID(subjectID)
	if err != nil {
		return ErrInvalidArgument
	}
	if err := sqlc.New().ForgetIdleSavingDigest(ctx, s.pool, sqlc.ForgetIdleSavingDigestParams{SubjectID: id, Week: pgtype.Date{Time: IdleSavingDigestWeek(week), Valid: true}}); err != nil {
		return fmt.Errorf("state: forget idle saving digest: %w", mapErr(err))
	}
	return nil
}

// PruneIdleSavingDigests implements IdleSavingDigestStore.
func (s *PgStore) PruneIdleSavingDigests(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := sqlc.New().PruneIdleSavingDigests(ctx, s.pool, pgtype.Date{Time: IdleSavingDigestWeek(cutoff), Valid: true})
	if err != nil {
		return 0, fmt.Errorf("state: prune idle saving digests: %w", mapErr(err))
	}
	return n, nil
}

// IdleSavingDigestOptedOut implements IdleSavingDigestStore.
func (s *PgStore) IdleSavingDigestOptedOut(ctx context.Context, subjectID string) (bool, error) {
	id, err := parsePgUUID(subjectID)
	if err != nil {
		return false, ErrInvalidArgument
	}
	ok, err := sqlc.New().IdleSavingDigestOptedOut(ctx, s.pool, id)
	if err != nil {
		return false, fmt.Errorf("state: idle saving digest opt-out: %w", mapErr(err))
	}
	return ok, nil
}

// OptOutIdleSavingDigestByToken implements IdleSavingDigestStore.
func (s *PgStore) OptOutIdleSavingDigestByToken(ctx context.Context, token string) (string, error) {
	id, err := sqlc.New().OptOutIdleSavingDigestByToken(ctx, s.pool, IdleSavingDigestTokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("state: idle saving digest unsubscribe: %w", mapErr(err))
	}
	return pgUUIDString(id), nil
}

// IdleSavingDigestSubjectByToken implements IdleSavingDigestStore.
func (s *PgStore) IdleSavingDigestSubjectByToken(ctx context.Context, token string) (string, error) {
	id, err := sqlc.New().IdleSavingDigestSubjectByToken(ctx, s.pool, IdleSavingDigestTokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("state: idle saving digest token: %w", mapErr(err))
	}
	return pgUUIDString(id), nil
}

// SetIdleSavingDigestOptOut implements IdleSavingDigestStore.
func (s *PgStore) SetIdleSavingDigestOptOut(ctx context.Context, subjectID string, optOut bool) error {
	id, err := parsePgUUID(subjectID)
	if err != nil {
		return ErrInvalidArgument
	}
	if optOut {
		err = sqlc.New().OptOutIdleSavingDigest(ctx, s.pool, id)
	} else {
		err = sqlc.New().OptInIdleSavingDigest(ctx, s.pool, id)
	}
	if err != nil {
		return fmt.Errorf("state: set idle saving digest opt-out: %w", mapErr(err))
	}
	return nil
}

type idleSavingDigestKey struct {
	subject string
	week    time.Time
}

// IdleSavingDigestRecorded implements IdleSavingDigestStore.
func (m *MemStore) IdleSavingDigestRecorded(_ context.Context, subjectID string, week time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.idleSavingDigests[idleSavingDigestKey{subjectID, IdleSavingDigestWeek(week)}]
	return ok, nil
}

// RecordIdleSavingDigest implements IdleSavingDigestStore.
func (m *MemStore) RecordIdleSavingDigest(_ context.Context, subjectID string, week time.Time, d IdleSavingDigest) error {
	if err := idleSavingDigestRecord(d); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.idleSavingDigests == nil {
		m.idleSavingDigests = map[idleSavingDigestKey]IdleSavingDigest{}
	}
	k := idleSavingDigestKey{subjectID, IdleSavingDigestWeek(week)}
	if _, ok := m.idleSavingDigests[k]; !ok {
		m.idleSavingDigests[k] = d
	}
	return nil
}

// ForgetIdleSavingDigest implements IdleSavingDigestStore.
func (m *MemStore) ForgetIdleSavingDigest(_ context.Context, subjectID string, week time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.idleSavingDigests, idleSavingDigestKey{subjectID, IdleSavingDigestWeek(week)})
	return nil
}

// PruneIdleSavingDigests implements IdleSavingDigestStore.
func (m *MemStore) PruneIdleSavingDigests(_ context.Context, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff = IdleSavingDigestWeek(cutoff)
	var n int64
	for k := range m.idleSavingDigests {
		if k.week.Before(cutoff) {
			delete(m.idleSavingDigests, k)
			n++
		}
	}
	return n, nil
}

// IdleSavingDigestOptedOut implements IdleSavingDigestStore.
func (m *MemStore) IdleSavingDigestOptedOut(_ context.Context, subjectID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.idleSavingDigestOptOuts[subjectID], nil
}

// OptOutIdleSavingDigestByToken implements IdleSavingDigestStore.
func (m *MemStore) OptOutIdleSavingDigestByToken(_ context.Context, token string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	subject, ok := m.idleSavingDigestSubject(token)
	if !ok {
		return "", ErrNotFound
	}
	if m.idleSavingDigestOptOuts == nil {
		m.idleSavingDigestOptOuts = map[string]bool{}
	}
	m.idleSavingDigestOptOuts[subject] = true
	return subject, nil
}

// IdleSavingDigestSubjectByToken implements IdleSavingDigestStore.
func (m *MemStore) IdleSavingDigestSubjectByToken(_ context.Context, token string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	subject, ok := m.idleSavingDigestSubject(token)
	if !ok {
		return "", ErrNotFound
	}
	return subject, nil
}

// idleSavingDigestSubject finds the token's subject; m.mu is held.
func (m *MemStore) idleSavingDigestSubject(token string) (string, bool) {
	hash := string(IdleSavingDigestTokenHash(token))
	for k, d := range m.idleSavingDigests {
		if d.UnsubscribeTokenSHA256 != nil && string(d.UnsubscribeTokenSHA256) == hash {
			return k.subject, true
		}
	}
	return "", false
}

// SetIdleSavingDigestOptOut implements IdleSavingDigestStore.
func (m *MemStore) SetIdleSavingDigestOptOut(_ context.Context, subjectID string, optOut bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !optOut {
		delete(m.idleSavingDigestOptOuts, subjectID)
		return nil
	}
	if m.idleSavingDigestOptOuts == nil {
		m.idleSavingDigestOptOuts = map[string]bool{}
	}
	m.idleSavingDigestOptOuts[subjectID] = true
	return nil
}

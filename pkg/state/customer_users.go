package state

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Customer360UserStore reads a platform tenant's end users
// (ADR-20261209093623 slice 3). Users are stored only as digests: an HMAC,
// under a per-account key, of SHA-256 of the token's sub. The key never
// leaves the store.
type Customer360UserStore interface {
	// Customer360TenantUsers counts each app's distinct users of the tenant
	// and how many of them had a failed request.
	Customer360TenantUsers(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AppUsers, error)
	// Customer360UserActivity is one user's requests per app. subjectHash
	// is the hex SHA-256 of the sub claim, as the gateway sends it.
	Customer360UserActivity(ctx context.Context, accountID, tenantID, subjectHash string, since, until time.Time) ([]Customer360UserApp, error)
}

// Customer360AppUsers counts one app's users of a tenant.
type Customer360AppUsers struct {
	AppID         string
	Users         int64
	AffectedUsers int64
}

// Customer360UserApp is one user's use of one app.
type Customer360UserApp struct {
	AppID    string
	Requests int64
	Errors   int64
	LastSeen time.Time
}

var _ Customer360UserStore = (*PgStore)(nil)

// subjectHashBytes decodes a gateway subject hash (api.SubjectHash); ok is false for anything
// but 64 lowercase hex characters.
func subjectHashBytes(h string) ([]byte, bool) {
	if len(h) != 2*sha256.Size {
		return nil, false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, false
		}
	}
	b, err := hex.DecodeString(h)
	return b, err == nil
}

func subjectDigest(key, hash []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(hash)
	return mac.Sum(nil)
}

// accountSubjectKey returns the account's digest key, creating it the first
// time when create is set. ok is false when the account has none.
func accountSubjectKey(ctx context.Context, db sqlc.DBTX, accountID string, create bool) ([]byte, bool, error) {
	acct := issueUUID(accountID)
	if !acct.Valid {
		return nil, false, ErrInvalidArgument
	}
	q := sqlc.New()
	for attempt := 0; attempt < 2; attempt++ {
		key, err := q.AccountSubjectKeyGet(ctx, db, acct)
		if err == nil {
			return key, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, false, fmt.Errorf("get subject key: %w", err)
		}
		if !create || attempt > 0 {
			break
		}
		// A concurrent first insert keeps its key; the next read sees it.
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, false, fmt.Errorf("subject key: %w", err)
		}
		if err := q.AccountSubjectKeyEnsure(ctx, db, sqlc.AccountSubjectKeyEnsureParams{AccountID: acct, Key: key}); err != nil {
			return nil, false, fmt.Errorf("ensure subject key: %w", err)
		}
	}
	return nil, false, nil
}

// eventSubjectDigest is the stored digest of the event's user, creating the
// account's key on first use. It is nil for an event without a tenant or a
// valid subject hash.
func eventSubjectDigest(ctx context.Context, tx pgx.Tx, event APIConsumerUsageEvent) ([]byte, error) {
	hash, ok := subjectHashBytes(event.SubjectHash)
	if !ok || event.PlatformTenantID == "" {
		return nil, nil
	}
	key, _, err := accountSubjectKey(ctx, tx, event.AccountID, true)
	if err != nil {
		return nil, err
	}
	return subjectDigest(key, hash), nil
}

// SubjectDigester turns a gateway subject hash (api.SubjectHash) into the
// digest apid stores, for writers outside the usage transaction such as
// request telemetry (ADR-20261209093623 slice 3c).
type SubjectDigester interface {
	SubjectDigest(ctx context.Context, accountID, subjectHash string) ([]byte, error)
}

var _ SubjectDigester = (*PgStore)(nil)

// SubjectDigest creates the account's key on first use. A key never
// changes once stored, so it is cached for the life of the process.
func (s *PgStore) SubjectDigest(ctx context.Context, accountID, subjectHash string) ([]byte, error) {
	hash, ok := subjectHashBytes(subjectHash)
	if !ok {
		return nil, ErrInvalidArgument
	}
	if s.subjectKeys != nil {
		if key, ok := s.subjectKeys.Load(accountID); ok {
			return subjectDigest(key.([]byte), hash), nil
		}
	}
	key, _, err := accountSubjectKey(ctx, s.pool, accountID, true)
	if err != nil {
		return nil, err
	}
	if s.subjectKeys != nil {
		s.subjectKeys.Store(accountID, key)
	}
	return subjectDigest(key, hash), nil
}

// recordTenantUserTx adds the event's requests to its user's minute. An
// event without a valid subject hash records nothing.
func recordTenantUserTx(ctx context.Context, tx pgx.Tx, event APIConsumerUsageEvent) error {
	if event.RequestCount <= 0 {
		return nil
	}
	digest, err := eventSubjectDigest(ctx, tx, event)
	if err != nil || digest == nil {
		return err
	}
	errs := min(max(event.ErrorCount, 0), event.RequestCount)
	err = sqlc.New().PlatformTenantUserMinuteAdd(ctx, tx, sqlc.PlatformTenantUserMinuteAddParams{
		AccountID: issueUUID(event.AccountID), PlatformTenantID: issueUUID(event.PlatformTenantID),
		AppID: issueUUID(event.AppID), SubjectDigest: digest,
		WindowStart: issueTime(event.WindowStart.UTC()), RequestCount: event.RequestCount, ErrorCount: errs})
	if err != nil {
		return fmt.Errorf("record tenant user minute: %w", err)
	}
	return nil
}

func (s *PgStore) Customer360TenantUsers(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AppUsers, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360TenantUsers(ctx, s.pool, sqlc.Customer360TenantUsersParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360AppUsers, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360AppUsers{AppID: issueID(r.AppID), Users: r.Users, AffectedUsers: r.AffectedUsers})
	}
	return out, nil
}

func (s *PgStore) Customer360UserActivity(ctx context.Context, accountID, tenantID, subjectHash string, since, until time.Time) ([]Customer360UserApp, error) {
	hash, ok := subjectHashBytes(subjectHash)
	if !ok || !until.After(since) {
		return nil, ErrInvalidArgument
	}
	key, ok, err := accountSubjectKey(ctx, s.pool, accountID, false)
	if err != nil || !ok {
		return []Customer360UserApp{}, err
	}
	rows, err := sqlc.New().Customer360UserActivity(ctx, s.pool, sqlc.Customer360UserActivityParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), SubjectDigest: subjectDigest(key, hash),
		Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360UserApp, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360UserApp{AppID: issueID(r.AppID), Requests: r.Requests, Errors: r.Errors, LastSeen: r.LastSeen.Time.UTC()})
	}
	return out, nil
}

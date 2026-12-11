package state

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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

// SubjectKeySealer seals and opens the per-account digest keys
// (account_subject_keys.key_sealed). apid wires the account seal domain
// (ADR 20261022111812), so no other daemon can derive a user's digest.
type SubjectKeySealer interface {
	SealSubjectKey(key []byte) ([]byte, error)
	OpenSubjectKey(sealed []byte) ([]byte, error)
}

// ErrSubjectKeyUnavailable reports that the store has no sealer, or the
// stored key would not open: users are not counted then.
var ErrSubjectKeyUnavailable = errors.New("state: subject key unavailable")

// subjectKeyring holds the sealer and the opened keys. A stored key never
// changes, so an opened key is cached for the life of the process.
type subjectKeyring struct {
	sealer atomic.Pointer[subjectKeySealerBox]
	cache  sync.Map
}

type subjectKeySealerBox struct{ SubjectKeySealer }

// SetSubjectKeySealer lets the store create and open digest keys. Without
// one, usage records no users and SubjectDigest fails.
func (s *PgStore) SetSubjectKeySealer(sealer SubjectKeySealer) {
	if s.subjectKeys == nil || sealer == nil {
		return
	}
	s.subjectKeys.sealer.Store(&subjectKeySealerBox{sealer})
}

// key returns the account's digest key, creating it the first time when
// create is set. ok is false when the account has none. Only a key read
// through the pool is cached: one read or inserted inside a transaction may
// still roll back, so a caller holding a transaction passes cache false and
// warms the cache after commit (warmSubjectKey).
func (r *subjectKeyring) key(ctx context.Context, db sqlc.DBTX, accountID string, create, cache bool) ([]byte, bool, error) {
	acct := issueUUID(accountID)
	if !acct.Valid {
		return nil, false, ErrInvalidArgument
	}
	if r == nil {
		return nil, false, ErrSubjectKeyUnavailable
	}
	if key, ok := r.cache.Load(accountID); ok {
		return key.([]byte), true, nil
	}
	box := r.sealer.Load()
	if box == nil {
		return nil, false, ErrSubjectKeyUnavailable
	}
	q := sqlc.New()
	for attempt := 0; attempt < 2; attempt++ {
		sealed, err := q.AccountSubjectKeyGet(ctx, db, acct)
		if err == nil {
			key, err := box.OpenSubjectKey(sealed)
			if err != nil {
				return nil, false, fmt.Errorf("%w: open: %w", ErrSubjectKeyUnavailable, err)
			}
			if len(key) != 32 {
				return nil, false, fmt.Errorf("%w: opened key is %d bytes", ErrSubjectKeyUnavailable, len(key))
			}
			if cache {
				r.cache.Store(accountID, key)
			}
			return key, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, false, fmt.Errorf("get subject key: %w", err)
		}
		if !create || attempt > 0 {
			break
		}
		// A concurrent first insert keeps its key; the next read opens it.
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, false, fmt.Errorf("subject key: %w", err)
		}
		sealed, err = box.SealSubjectKey(key)
		if err != nil {
			return nil, false, fmt.Errorf("%w: seal: %w", ErrSubjectKeyUnavailable, err)
		}
		if err := q.AccountSubjectKeyEnsure(ctx, db, sqlc.AccountSubjectKeyEnsureParams{AccountID: acct, KeySealed: sealed}); err != nil {
			return nil, false, fmt.Errorf("ensure subject key: %w", err)
		}
	}
	return nil, false, nil
}

// eventSubjectDigest is the stored digest of the event's user, creating the
// account's key on first use. It is nil for an event without a tenant or a
// valid subject hash, and while the key is unavailable: a usage event is
// billed whether or not its user can be counted.
func (r *subjectKeyring) eventSubjectDigest(ctx context.Context, tx pgx.Tx, event APIConsumerUsageEvent) ([]byte, error) {
	hash, ok := subjectHashBytes(event.SubjectHash)
	if !ok || event.PlatformTenantID == "" {
		return nil, nil
	}
	key, _, err := r.key(ctx, tx, event.AccountID, true, false)
	if errors.Is(err, ErrSubjectKeyUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return subjectDigest(key, hash), nil
}

// warmSubjectKey caches the event's account key once the transaction that
// may have created it has committed. Errors are ignored: the next event reads
// the key again.
func (r *subjectKeyring) warmSubjectKey(ctx context.Context, db sqlc.DBTX, event APIConsumerUsageEvent) {
	if _, ok := subjectHashBytes(event.SubjectHash); !ok || event.PlatformTenantID == "" {
		return
	}
	_, _, _ = r.key(ctx, db, event.AccountID, false, true)
}

// SubjectDigester turns a gateway subject hash (api.SubjectHash) into the
// digest apid stores, for writers outside the usage transaction such as
// request telemetry (ADR-20261209093623 slice 3c).
type SubjectDigester interface {
	SubjectDigest(ctx context.Context, accountID, subjectHash string) ([]byte, error)
}

var _ SubjectDigester = (*PgStore)(nil)

// SubjectDigest creates the account's key on first use.
func (s *PgStore) SubjectDigest(ctx context.Context, accountID, subjectHash string) ([]byte, error) {
	hash, ok := subjectHashBytes(subjectHash)
	if !ok {
		return nil, ErrInvalidArgument
	}
	key, _, err := s.subjectKeys.key(ctx, s.pool, accountID, true, true)
	if err != nil {
		return nil, err
	}
	return subjectDigest(key, hash), nil
}

// recordTenantUserTx adds the event's requests to its user's minute. An
// event without a valid subject hash records nothing.
func recordTenantUserTx(ctx context.Context, tx pgx.Tx, keys *subjectKeyring, event APIConsumerUsageEvent) error {
	if event.RequestCount <= 0 {
		return nil
	}
	digest, err := keys.eventSubjectDigest(ctx, tx, event)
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
	key, ok, err := s.subjectKeys.key(ctx, s.pool, accountID, false, true)
	if errors.Is(err, ErrSubjectKeyUnavailable) || (err == nil && !ok) {
		return []Customer360UserApp{}, nil
	}
	if err != nil {
		return nil, err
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

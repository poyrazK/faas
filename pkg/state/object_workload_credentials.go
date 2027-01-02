package state

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ObjectWorkloadCredentialAccessKeyPrefix starts every workload credential's
// access key (ADR-20261122191423 slice 2). Customer and compute keys start
// GRGA, so a key names the table it lives in.
const ObjectWorkloadCredentialAccessKeyPrefix = "GRGW"

// ObjectWorkloadCredentialMaxTTL is the longest a workload credential lives.
const ObjectWorkloadCredentialMaxTTL = api.WorkloadObjectCredentialTTL

// ObjectWorkloadCredentialManagedPrefix marks a resolved workload credential
// in the ObjectS3Credential shape the gateway authorizes.
const ObjectWorkloadCredentialManagedPrefix = "WORKLOAD"

// ObjectWorkloadCredential is one instance's short-lived S3 credential for a
// bucket its app's gregale.yaml `uses:` grants. It is never listed with the
// account's credentials, never cloned and does not count against the
// per-bucket key cap.
type ObjectWorkloadCredential struct {
	ID           string
	AccountID    string
	BucketID     string
	CallerAppID  string
	InstanceID   string
	AccessKeyID  string
	SecretSealed []byte
	KID          string
	Permission   string
	KeyPrefix    string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	// BindingID is the keyless compute binding the credential was issued
	// from (ADR-20261208152756), empty for a uses: grant. Such a credential
	// resolves only while the binding is active, with its current scope.
	BindingID string
	// JobRunID and TaskIndex name the job task a run-scoped credential was
	// issued to (ADR-20261211103408); such a credential has no CallerAppID
	// and resolves only while that task's attempt holds its lease on
	// InstanceID. WriteKeyPrefix is the run's output prefix.
	JobRunID       string
	TaskIndex      int
	WriteKeyPrefix string
	// SandboxID is the sandbox session a bucket folder's credential was
	// issued to (ADR-20261231182920 §3); such a credential has no CallerAppID,
	// is read-only, and resolves only while the session runs on InstanceID and
	// still has the folder.
	SandboxID string
}

// ObjectWorkloadCredentialStore issues and sweeps workload credentials.
// ResolveObjectS3Credential resolves their access keys.
type ObjectWorkloadCredentialStore interface {
	CreateObjectWorkloadCredential(context.Context, ObjectWorkloadCredential) error
	DeleteExpiredObjectWorkloadCredentials(ctx context.Context, before time.Time, limit int) (int64, error)
	// CountLiveObjectWorkloadCredentials counts one instance's unexpired
	// credentials for one bucket, so apid can cap how many it holds.
	CountLiveObjectWorkloadCredentials(ctx context.Context, instanceID, bucketID string) (int, error)
	// CountLiveSandboxBucketCredentials counts the unexpired credentials a
	// sandbox session has on one instance for one bucket folder.
	CountLiveSandboxBucketCredentials(ctx context.Context, sandboxID, instanceID, bucketID, keyPrefix string) (int, error)
	// ListLiveObjectWorkloadCredentials returns callerAppID's unexpired
	// uses:-grant credentials (ID, BucketID, Permission and KeyPrefix only);
	// credentials issued from a keyless binding follow the binding instead.
	ListLiveObjectWorkloadCredentials(ctx context.Context, callerAppID string) ([]ObjectWorkloadCredential, error)
	// DeleteObjectWorkloadCredentials revokes callerAppID's credentials ids.
	DeleteObjectWorkloadCredentials(ctx context.Context, callerAppID string, ids []string) (int64, error)
	// RegrantObjectWorkloadCredentials moves callerAppID's credentials ids to
	// permission and keyPrefix ("" for the whole bucket).
	RegrantObjectWorkloadCredentials(ctx context.Context, callerAppID string, ids []string, permission, keyPrefix string) (int64, error)
}

func validObjectS3Permission(p string) bool {
	return p == ObjectBucketPermissionRead || p == ObjectBucketPermissionWrite || p == ObjectBucketPermissionReadWrite
}

func validObjectWorkloadCredential(c ObjectWorkloadCredential) bool {
	caller := (validUUID(c.CallerAppID) && c.JobRunID == "" && c.TaskIndex == 0 && c.WriteKeyPrefix == "" && c.SandboxID == "") ||
		(c.CallerAppID == "" && validUUID(c.JobRunID) && c.TaskIndex >= 0 && c.BindingID == "" && c.SandboxID == "" &&
			len(c.WriteKeyPrefix) <= 512 && !strings.HasPrefix(c.WriteKeyPrefix, "/")) ||
		(c.CallerAppID == "" && validUUID(c.SandboxID) && c.JobRunID == "" && c.TaskIndex == 0 && c.BindingID == "" && c.WriteKeyPrefix == "" &&
			c.Permission == ObjectBucketPermissionRead)
	return validUUID(c.ID) && validUUID(c.AccountID) && validUUID(c.BucketID) && caller &&
		c.InstanceID != "" && len(c.InstanceID) <= 128 &&
		strings.HasPrefix(c.AccessKeyID, ObjectWorkloadCredentialAccessKeyPrefix) && len(c.AccessKeyID) == 20 &&
		len(c.SecretSealed) > 0 && c.KID != "" && len(c.KID) <= api.AgeRecipientMaxBytes &&
		validObjectS3Permission(c.Permission) &&
		len(c.KeyPrefix) <= 512 && !strings.HasPrefix(c.KeyPrefix, "/") &&
		!c.CreatedAt.IsZero() && c.ExpiresAt.After(c.CreatedAt) && !c.ExpiresAt.After(c.CreatedAt.Add(ObjectWorkloadCredentialMaxTTL+5*time.Minute)) &&
		(c.BindingID == "" || validUUID(c.BindingID))
}

// objectWorkloadAsS3Credential is the credential shape the gateway already
// authorizes: a compute-style key (ManagedAppID set, so never bucket
// settings) limited to its key prefix.
func objectWorkloadAsS3Credential(c ObjectWorkloadCredential, bucket ObjectBucket) ObjectS3Credential {
	managedApp := c.CallerAppID
	if managedApp == "" {
		// A job task's or sandbox session's credential acts for the bucket's own app: still a
		// compute-style key, so it never reaches bucket settings.
		managedApp = bucket.AppID
	}
	return ObjectS3Credential{
		ID: c.ID, AccountID: c.AccountID, BucketID: c.BucketID, AccessKeyID: c.AccessKeyID,
		SecretSealed: append([]byte(nil), c.SecretSealed...), KID: c.KID, Label: "workload", Permission: c.Permission,
		Status: ObjectS3CredentialStatusActive, CreatedAt: c.CreatedAt,
		ManagedAppID: managedApp, ManagedScope: bucket.Scope, ManagedPrefix: ObjectWorkloadCredentialManagedPrefix,
		KeyPrefix: c.KeyPrefix, WriteKeyPrefix: c.WriteKeyPrefix,
	}
}

func isObjectWorkloadAccessKey(accessKeyID string) bool {
	return strings.HasPrefix(accessKeyID, ObjectWorkloadCredentialAccessKeyPrefix)
}

// PgStore

func (s *PgStore) CreateObjectWorkloadCredential(ctx context.Context, c ObjectWorkloadCredential) error {
	if !validObjectWorkloadCredential(c) {
		return ErrInvalidArgument
	}
	prefix := pgtype.Text{String: c.KeyPrefix, Valid: c.KeyPrefix != ""}
	if c.JobRunID != "" {
		return mapErr(sqlc.New().ObjectWorkloadJobCredentialInsert(ctx, s.pool, sqlc.ObjectWorkloadJobCredentialInsertParams{
			ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), BucketID: mustPgUUID(c.BucketID),
			InstanceID: c.InstanceID, AccessKeyID: c.AccessKeyID, SecretSealed: c.SecretSealed, Kid: c.KID, Permission: c.Permission,
			KeyPrefix: prefix, CreatedAt: pgtype.Timestamptz{Time: c.CreatedAt.UTC(), Valid: true}, ExpiresAt: pgtype.Timestamptz{Time: c.ExpiresAt.UTC(), Valid: true},
			JobRunID: mustPgUUID(c.JobRunID), TaskIndex: pgtype.Int4{Int32: int32(c.TaskIndex), Valid: true},
			WriteKeyPrefix: pgtype.Text{String: c.WriteKeyPrefix, Valid: c.WriteKeyPrefix != ""},
		}))
	}
	if c.SandboxID != "" {
		return mapErr(sqlc.New().ObjectWorkloadSandboxCredentialInsert(ctx, s.pool, sqlc.ObjectWorkloadSandboxCredentialInsertParams{
			ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), BucketID: mustPgUUID(c.BucketID),
			InstanceID: c.InstanceID, AccessKeyID: c.AccessKeyID, SecretSealed: c.SecretSealed, Kid: c.KID,
			KeyPrefix: prefix, CreatedAt: pgtype.Timestamptz{Time: c.CreatedAt.UTC(), Valid: true}, ExpiresAt: pgtype.Timestamptz{Time: c.ExpiresAt.UTC(), Valid: true},
			SandboxID: mustPgUUID(c.SandboxID),
		}))
	}
	return mapErr(sqlc.New().ObjectWorkloadCredentialInsert(ctx, s.pool, sqlc.ObjectWorkloadCredentialInsertParams{
		ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), BucketID: mustPgUUID(c.BucketID), CallerAppID: mustPgUUID(c.CallerAppID),
		InstanceID: c.InstanceID, AccessKeyID: c.AccessKeyID, SecretSealed: c.SecretSealed, Kid: c.KID, Permission: c.Permission,
		KeyPrefix: prefix, CreatedAt: pgtype.Timestamptz{Time: c.CreatedAt.UTC(), Valid: true}, ExpiresAt: pgtype.Timestamptz{Time: c.ExpiresAt.UTC(), Valid: true},
		BindingID: pgUUIDOrNull(c.BindingID),
	}))
}

func (s *PgStore) DeleteExpiredObjectWorkloadCredentials(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit < 1 || limit > 10_000 {
		limit = 1000
	}
	n, err := sqlc.New().ObjectWorkloadCredentialDeleteExpired(ctx, s.pool, sqlc.ObjectWorkloadCredentialDeleteExpiredParams{
		Before: pgtype.Timestamptz{Time: before.UTC(), Valid: true}, BatchLimit: int32(limit)})
	return n, mapErr(err)
}

func (s *PgStore) CountLiveObjectWorkloadCredentials(ctx context.Context, instanceID, bucketID string) (int, error) {
	if !validUUID(bucketID) {
		return 0, ErrInvalidArgument
	}
	n, err := sqlc.New().ObjectWorkloadCredentialCountLive(ctx, s.pool, sqlc.ObjectWorkloadCredentialCountLiveParams{InstanceID: instanceID, BucketID: mustPgUUID(bucketID)})
	return int(n), mapErr(err)
}

func (s *PgStore) CountLiveSandboxBucketCredentials(ctx context.Context, sandboxID, instanceID, bucketID, keyPrefix string) (int, error) {
	if !validUUID(sandboxID) || !validUUID(bucketID) {
		return 0, ErrInvalidArgument
	}
	n, err := sqlc.New().ObjectWorkloadSandboxCredentialCountLive(ctx, s.pool, sqlc.ObjectWorkloadSandboxCredentialCountLiveParams{
		InstanceID: instanceID, BucketID: mustPgUUID(bucketID), SandboxID: mustPgUUID(sandboxID), KeyPrefix: keyPrefix})
	return int(n), mapErr(err)
}

func (s *PgStore) ListLiveObjectWorkloadCredentials(ctx context.Context, callerAppID string) ([]ObjectWorkloadCredential, error) {
	if !validUUID(callerAppID) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ObjectWorkloadCredentialListLiveForApp(ctx, s.pool, mustPgUUID(callerAppID))
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]ObjectWorkloadCredential, 0, len(rows))
	for _, row := range rows {
		out = append(out, ObjectWorkloadCredential{ID: pgUUIDString(row.ID), BucketID: pgUUIDString(row.BucketID), CallerAppID: callerAppID,
			Permission: row.Permission, KeyPrefix: row.KeyPrefix.String})
	}
	return out, nil
}

func (s *PgStore) DeleteObjectWorkloadCredentials(ctx context.Context, callerAppID string, ids []string) (int64, error) {
	if !validUUID(callerAppID) {
		return 0, ErrInvalidArgument
	}
	if len(ids) == 0 {
		return 0, nil
	}
	pgIDs := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if !validUUID(id) {
			return 0, ErrInvalidArgument
		}
		pgIDs = append(pgIDs, mustPgUUID(id))
	}
	n, err := sqlc.New().ObjectWorkloadCredentialDelete(ctx, s.pool, sqlc.ObjectWorkloadCredentialDeleteParams{CallerAppID: mustPgUUID(callerAppID), Ids: pgIDs})
	return n, mapErr(err)
}

func (s *PgStore) RegrantObjectWorkloadCredentials(ctx context.Context, callerAppID string, ids []string, permission, keyPrefix string) (int64, error) {
	if !validUUID(callerAppID) || !validObjectS3Permission(permission) {
		return 0, ErrInvalidArgument
	}
	if len(ids) == 0 {
		return 0, nil
	}
	pgIDs := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if !validUUID(id) {
			return 0, ErrInvalidArgument
		}
		pgIDs = append(pgIDs, mustPgUUID(id))
	}
	n, err := sqlc.New().ObjectWorkloadCredentialRegrant(ctx, s.pool, sqlc.ObjectWorkloadCredentialRegrantParams{
		CallerAppID: mustPgUUID(callerAppID), Ids: pgIDs, Permission: permission,
		KeyPrefix: pgtype.Text{String: keyPrefix, Valid: keyPrefix != ""},
	})
	return n, mapErr(err)
}

func (s *PgStore) resolveObjectWorkloadCredential(ctx context.Context, accessKeyID string) (ObjectS3Credential, ObjectBucket, error) {
	row, err := sqlc.New().ObjectWorkloadCredentialResolve(ctx, s.pool, accessKeyID)
	if err != nil {
		return ObjectS3Credential{}, ObjectBucket{}, mapErr(err)
	}
	bucket := ObjectBucket{
		ID: pgUUIDString(row.BucketID), OrgID: pgUUIDString(row.OrgID), AccountID: pgUUIDString(row.AccountID), AppID: pgUUIDString(row.AppID),
		Name: row.BucketName, Scope: row.BucketScope, Region: row.BucketRegion,
		BackendID: row.BackendID, BackendFingerprint: row.BackendFingerprint, PhysicalName: row.PhysicalName,
		State: row.BucketState, CreatedAt: row.BucketCreatedAt.Time, UpdatedAt: row.BucketUpdatedAt.Time,
	}
	c := ObjectWorkloadCredential{
		ID: pgUUIDString(row.ID), AccountID: pgUUIDString(row.AccountID), BucketID: pgUUIDString(row.BucketID), CallerAppID: pgUUIDString(row.CallerAppID),
		AccessKeyID: row.AccessKeyID, SecretSealed: row.SecretSealed, KID: row.Kid, Permission: row.Permission, KeyPrefix: row.KeyPrefix,
		CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time, BindingID: pgUUIDStringNullable(row.BindingID),
		JobRunID: pgUUIDStringNullable(row.JobRunID), WriteKeyPrefix: row.WriteKeyPrefix, SandboxID: pgUUIDStringNullable(row.SandboxID),
	}
	if !row.CallerAppID.Valid {
		c.CallerAppID = ""
	}
	return objectWorkloadAsS3Credential(c, bucket), bucket, nil
}

// MemStore

func (m *MemStore) CreateObjectWorkloadCredential(ctx context.Context, c ObjectWorkloadCredential) error {
	if !validObjectWorkloadCredential(c) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objectWorkloadCredentials == nil {
		m.objectWorkloadCredentials = map[string]ObjectWorkloadCredential{}
	}
	for _, existing := range m.objectWorkloadCredentials {
		if existing.AccessKeyID == c.AccessKeyID || existing.ID == c.ID {
			return ErrConflict
		}
	}
	c.SecretSealed = append([]byte(nil), c.SecretSealed...)
	m.objectWorkloadCredentials[c.ID] = c
	return nil
}

func (m *MemStore) DeleteExpiredObjectWorkloadCredentials(_ context.Context, before time.Time, limit int) (int64, error) {
	if limit < 1 || limit > 10_000 {
		limit = 1000
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, c := range m.objectWorkloadCredentials {
		if n >= int64(limit) {
			break
		}
		if !c.ExpiresAt.After(before) {
			delete(m.objectWorkloadCredentials, id)
			n++
		}
	}
	return n, nil
}

func (m *MemStore) CountLiveObjectWorkloadCredentials(_ context.Context, instanceID, bucketID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	n := 0
	for _, c := range m.objectWorkloadCredentials {
		if c.InstanceID == instanceID && c.BucketID == bucketID && c.ExpiresAt.After(now) {
			n++
		}
	}
	return n, nil
}

func (m *MemStore) CountLiveSandboxBucketCredentials(_ context.Context, sandboxID, instanceID, bucketID, keyPrefix string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	n := 0
	for _, c := range m.objectWorkloadCredentials {
		if c.SandboxID == sandboxID && c.InstanceID == instanceID && c.BucketID == bucketID && c.KeyPrefix == keyPrefix && c.ExpiresAt.After(now) {
			n++
		}
	}
	return n, nil
}

func (m *MemStore) ListLiveObjectWorkloadCredentials(_ context.Context, callerAppID string) ([]ObjectWorkloadCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var out []ObjectWorkloadCredential
	for _, c := range m.objectWorkloadCredentials {
		if c.CallerAppID == callerAppID && c.BindingID == "" && c.ExpiresAt.After(now) {
			out = append(out, ObjectWorkloadCredential{ID: c.ID, BucketID: c.BucketID, CallerAppID: c.CallerAppID, Permission: c.Permission, KeyPrefix: c.KeyPrefix})
		}
	}
	return out, nil
}

func (m *MemStore) DeleteObjectWorkloadCredentials(_ context.Context, callerAppID string, ids []string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, id := range ids {
		if c, ok := m.objectWorkloadCredentials[id]; ok && c.CallerAppID == callerAppID {
			delete(m.objectWorkloadCredentials, id)
			n++
		}
	}
	return n, nil
}

func (m *MemStore) RegrantObjectWorkloadCredentials(_ context.Context, callerAppID string, ids []string, permission, keyPrefix string) (int64, error) {
	if !validObjectS3Permission(permission) {
		return 0, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, id := range ids {
		if c, ok := m.objectWorkloadCredentials[id]; ok && c.CallerAppID == callerAppID {
			c.Permission, c.KeyPrefix = permission, keyPrefix
			m.objectWorkloadCredentials[id] = c
			n++
		}
	}
	return n, nil
}

// workloadCredentialHolderLiveLocked mirrors the resolve query's caller and
// instance checks: the caller app exists and the instance still holds a VM.
func (m *MemStore) workloadCredentialHolderLiveLocked(c ObjectWorkloadCredential) bool {
	if c.JobRunID != "" {
		return m.jobTaskCredentialHolderLiveLocked(c)
	}
	if c.SandboxID != "" {
		// Sandbox sessions live in the agent store (pkg/state/agents), which
		// has no in-memory form: only Postgres can say one still runs.
		return false
	}
	app, ok := m.apps[c.CallerAppID]
	if !ok || app.Status == AppDeleted {
		return false
	}
	instance, ok := m.instances[c.InstanceID]
	if !ok || instance.AppID != c.CallerAppID {
		return false
	}
	switch State(instance.State) {
	case StateParked, StateStopped, StateFailed, StateEvictingAccountDeleting:
		return false
	}
	return true
}

// resolveObjectWorkloadCredentialLocked mirrors ObjectWorkloadCredentialResolve.
func (m *MemStore) resolveObjectWorkloadCredentialLocked(accessKeyID string) (ObjectS3Credential, ObjectBucket, error) {
	now := time.Now()
	for _, c := range m.objectWorkloadCredentials {
		if c.AccessKeyID != accessKeyID || !c.ExpiresAt.After(now) {
			continue
		}
		if c.BindingID != "" {
			// Mirrors the resolve query's keyless-binding join: the binding's
			// current permission and prefix apply while it stays active.
			binding, ok := m.objectS3Credentials[c.BindingID]
			if !ok || binding.Status != ObjectS3CredentialStatusActive || !binding.Keyless || binding.BucketID != c.BucketID || binding.ManagedAppID != c.CallerAppID {
				return ObjectS3Credential{}, ObjectBucket{}, ErrNotFound
			}
			c.Permission, c.KeyPrefix = binding.Permission, binding.KeyPrefix
		}
		bucket, ok := m.objectBuckets[c.BucketID]
		if !ok || bucket.AccountID != c.AccountID || bucket.State != "ready" || !m.cloneBucketAccessibleLocked(bucket) ||
			!m.workloadCredentialHolderLiveLocked(c) ||
			!m.objectCredentialLiveLocked(ObjectS3Credential{ManagedAppID: objectWorkloadAsS3Credential(c, bucket).ManagedAppID, BucketID: c.BucketID, AccountID: c.AccountID, Status: ObjectS3CredentialStatusActive}, bucket) {
			return ObjectS3Credential{}, ObjectBucket{}, ErrNotFound
		}
		return objectWorkloadAsS3Credential(c, bucket), bucket, nil
	}
	return ObjectS3Credential{}, ObjectBucket{}, ErrNotFound
}

func (m *MemStore) isObjectWorkloadCredentialLocked(id string) bool {
	_, ok := m.objectWorkloadCredentials[id]
	return ok
}

// jobTaskCredentialHolderLiveLocked mirrors the resolve query's job branch:
// the task's attempt still holds its lease on the credential's instance and
// its run is unfinished.
func (m *MemStore) jobTaskCredentialHolderLiveLocked(c ObjectWorkloadCredential) bool {
	task, ok := m.jobTasks[c.JobRunID][c.TaskIndex]
	run, runOK := m.jobRuns[c.JobRunID]
	return ok && runOK && run.AccountID == c.AccountID && (run.AggregateStatus == "queued" || run.AggregateStatus == "running") &&
		task.Status == "claimed" && task.InstanceID != nil && *task.InstanceID == c.InstanceID &&
		task.LeaseExpiresAt != nil && task.LeaseExpiresAt.After(time.Now())
}

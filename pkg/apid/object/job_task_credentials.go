package object

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// JobTaskCredentialRequest names the job task attempt a run-scoped
// credential is issued to (ADR-20261211103408 §5).
type JobTaskCredentialRequest struct {
	Account    state.Account
	Bucket     state.ObjectBucket
	RunID      string
	TaskIndex  int
	InstanceID string
	// ReadPrefix is the run's prefix; WritePrefix its output prefix, empty
	// for a read-only credential.
	ReadPrefix  string
	WritePrefix string
	// LeaseExpiresAt bounds the credential: it never outlives the attempt.
	LeaseExpiresAt time.Time
}

// JobTaskCredential is an issued run-scoped credential.
type JobTaskCredential struct {
	AccessKeyID     string
	SecretAccessKey string
	Token           string
	ExpiresAt       time.Time
	Endpoint        string
	Region          string
}

// IssueJobTaskCredential issues a short-lived GRGW credential limited to one
// job task attempt: read under ReadPrefix (and WritePrefix), write only under
// WritePrefix. It resolves at the gateway only while the attempt holds its
// lease on InstanceID.
func (s *Service) IssueJobTaskCredential(ctx context.Context, req JobTaskCredentialRequest, now time.Time) (JobTaskCredential, error) {
	store, ok := s.Host.Store().(state.ObjectWorkloadCredentialStore)
	if !ok || !s.ObjectStorageEnabled() || !s.ObjectStorageSecretSealReady() {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	live, err := store.CountLiveObjectWorkloadCredentials(ctx, req.InstanceID, req.Bucket.ID)
	if err != nil {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	if live >= api.JobPrefixMaxLiveTaskCredentials {
		return JobTaskCredential{}, ErrWorkloadCredentialLimit
	}
	recipients, kid, err := s.Host.StorageCredentialRecipients()
	if err != nil {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	accessKeyID, secretAccessKey, err := api.GenerateObjectS3Credential()
	if err != nil {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	accessKeyID = state.ObjectWorkloadCredentialAccessKeyPrefix + strings.TrimPrefix(accessKeyID, api.ObjectS3AccessKeyPrefix)
	sealed, err := secretbox.SealBytesTo(recipients, s3gateway.CredentialSecretNamespace, []byte(secretAccessKey), 64)
	if err != nil {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	now = now.UTC().Truncate(time.Second)
	expires := now.Add(WorkloadCredentialTTL)
	if lease := req.LeaseExpiresAt.UTC().Truncate(time.Second); lease.Before(expires) {
		expires = lease
	}
	if !expires.After(now) {
		return JobTaskCredential{}, objectstorage.ErrUnavailable
	}
	permission := state.ObjectBucketPermissionRead
	if req.WritePrefix != "" {
		permission = state.ObjectBucketPermissionReadWrite
	}
	credential := state.ObjectWorkloadCredential{
		ID: uuid.NewString(), AccountID: req.Account.ID, BucketID: req.Bucket.ID, InstanceID: req.InstanceID,
		AccessKeyID: accessKeyID, SecretSealed: sealed, KID: kid, Permission: permission, KeyPrefix: req.ReadPrefix,
		JobRunID: req.RunID, TaskIndex: req.TaskIndex, WriteKeyPrefix: req.WritePrefix, CreatedAt: now, ExpiresAt: expires,
	}
	if err := store.CreateObjectWorkloadCredential(ctx, credential); err != nil {
		return JobTaskCredential{}, err
	}
	s.Host.EmitAudit(ctx, "object_storage.job_task_credential_issued", &req.Account.ID, map[string]any{
		"run_id": req.RunID, "task_index": req.TaskIndex, "instance_id": req.InstanceID, "bucket_id": req.Bucket.ID,
		"credential_id": credential.ID, "access_key_id": accessKeyID, "permission": permission,
		"key_prefix": req.ReadPrefix, "write_key_prefix": req.WritePrefix, "expires_at": expires,
	})
	return JobTaskCredential{AccessKeyID: accessKeyID, SecretAccessKey: secretAccessKey, Token: credential.ID, ExpiresAt: expires,
		Endpoint: s.Host.ObjectStorage().PublicEndpoint, Region: s.Host.ObjectStorage().PublicRegion}, nil
}

// PresignJobTaskGet signs a path-style GET of bucket/key (at versionID when
// set) with c, valid until c expires. The URL reaches the Gregale S3 gateway,
// which meters it and stops honouring it when the attempt ends.
func PresignJobTaskGet(ctx context.Context, c JobTaskCredential, bucket, key, versionID string, now time.Time) (string, time.Time, error) {
	ttl := c.ExpiresAt.Sub(now)
	if ttl > api.JobPrefixPresignMaxTTL {
		ttl = api.JobPrefixPresignMaxTTL
	}
	if ttl < time.Second {
		return "", time.Time{}, objectstorage.ErrUnavailable
	}
	base, err := url.Parse(strings.TrimSuffix(c.Endpoint, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", time.Time{}, objectstorage.ErrUnavailable
	}
	u := *base
	u.Path = strings.TrimSuffix(base.Path, "/") + "/" + bucket + "/" + key
	u.RawPath = strings.TrimSuffix(base.EscapedPath(), "/") + "/" + url.PathEscape(bucket) + "/" + escapeKey(key)
	q := url.Values{}
	if versionID != "" {
		q.Set("versionId", versionID)
	}
	q.Set("X-Amz-Expires", formatSeconds(ttl))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", time.Time{}, objectstorage.ErrUnavailable
	}
	signed, _, err := v4.NewSigner().PresignHTTP(ctx, aws.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey},
		req, "UNSIGNED-PAYLOAD", "s3", c.Region, now.UTC())
	if err != nil {
		return "", time.Time{}, objectstorage.ErrUnavailable
	}
	return signed, now.Add(ttl).UTC(), nil
}

// escapeKey escapes each segment of an object key, keeping its slashes.
func escapeKey(key string) string {
	segments := strings.Split(key, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

func formatSeconds(d time.Duration) string { return strconv.FormatInt(int64(d/time.Second), 10) }

package state

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	ObjectS3CredentialStatusActive  = "active"
	ObjectS3CredentialStatusRevoked = "revoked"
)

// ObjectS3Credential contains the recoverable signing material only in its
// sealed form. SecretSealed must never be projected into an API response or
// log. A credential is deliberately bound to one logical bucket so duplicate
// bucket names in different apps cannot become ambiguous at s3.gregale.dev.
type ObjectS3Credential struct {
	ID                   string
	IssuerAccountID      string
	IssuerAccessRevision int64
	AccountID            string
	BucketID             string
	AccessKeyID          string
	SecretSealed         []byte
	KID                  string
	Label                string
	Permission           string
	Status               string
	CreatedAt            time.Time
	LastUsedAt           *time.Time
	RevokedAt            *time.Time
	// ManagedAppID, ManagedScope and ManagedPrefix are set only for a
	// compute binding. Empty values preserve the legacy customer-created
	// credential shape.
	ManagedAppID  string
	ManagedScope  string
	ManagedPrefix string
	// KeyPrefix limits a compute binding's key, and the rotation stage that
	// keeps its previous key, to object keys under it (ADR-20261106114500).
	// Empty allows the whole bucket. The S3 gateway enforces it.
	KeyPrefix string
	// WriteKeyPrefix is set only on a job task's run-scoped workload
	// credential (ADR-20261211103408): reads stay under KeyPrefix or this
	// prefix, and every write must be under it. Empty leaves KeyPrefix as the
	// one scope for reads and writes.
	WriteKeyPrefix string
	// Keyless marks a compute binding whose key is never delivered and never
	// resolves (ADR-20261208152756): its app receives short-lived workload
	// credentials issued from the binding instead.
	Keyless bool
	// A rotation stage temporarily keeps the previous key valid while the
	// binding's current key is delivered to replacement workloads. Stages are
	// hidden from customer credential inventories.
	RotationParentID  string
	RotationWakeID    string
	RotationStampedAt *time.Time
	// URL is private authority for a single branded signed request. Its secret
	// is never returned to the caller or included in credential inventories.
	URL *ObjectURLCapability `json:"-"`
}

// ObjectS3CredentialRotationRequest switches the binding's current key and
// its two sealed runtime secrets in one transaction. The previous key is
// staged as a hidden credential until the rolling refresh finishes.
type ObjectS3CredentialRotationRequest struct {
	AccountID, BucketID, BindingID, WakeID string
	AccessKeyID, KID                       string
	SecretSealed                           []byte
	Secrets                                []AppSecret
}

// ObjectS3ComputeBindingCreateRequest contains everything needed to create a
// binding. Stores commit its credential and six managed secrets together.
type ObjectS3ComputeBindingCreateRequest struct {
	Credential              ObjectS3Credential
	Secrets                 []AppSecret
	MaxCredentialsPerBucket int
	MaxSecretsPerApp        int
	// Borrowed binds an app other than the bucket's owner, in the same
	// account: a route split's app holds its own key on the source app's
	// bucket (ADR-20261121170000 amendment 4). Without it the holder must
	// own the bucket.
	Borrowed bool
	// BucketScope is the scope the caller read the bucket in. The binding is
	// refused with ErrConflict when it changed: a first production release
	// moves buckets to production (ADR-20261223170000). Empty skips the check.
	BucketScope string
}

// HeldObjectS3ComputeBinding is an active compute binding an app holds, with
// the app that owns its bucket (the holder itself unless it was borrowed).
type HeldObjectS3ComputeBinding struct {
	Credential  ObjectS3Credential
	BucketAppID string
}

// ObjectS3HeldBindingStore lists the compute bindings an app holds, on its
// own buckets and on buckets it borrowed.
type ObjectS3HeldBindingStore interface {
	ObjectS3ComputeBindingsHeldBy(ctx context.Context, accountID, appID string) ([]HeldObjectS3ComputeBinding, error)
}

func validObjectS3ComputeBindingCreateRequest(req ObjectS3ComputeBindingCreateRequest) bool {
	c := req.Credential
	if !validObjectS3Credential(c) || c.ManagedAppID == "" || c.IssuerAccountID != "" || c.IssuerAccessRevision != 0 || req.MaxCredentialsPerBucket < 1 || req.MaxSecretsPerApp < 1 {
		return false
	}
	for _, id := range []string{c.ID, c.AccountID, c.BucketID, c.ManagedAppID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	suffixes := []string{"_ENDPOINT", "_REGION", "_BUCKET", "_ACCESS_KEY_ID", "_SECRET_ACCESS_KEY", "_ADDRESSING_STYLE"}
	var optional []string
	if c.Keyless {
		suffixes, optional = api.ObjectStorageKeylessBindingSuffixes, api.ObjectStorageKeylessAWSDefaults
	}
	required := make([]string, 0, len(suffixes))
	for _, suffix := range suffixes {
		required = append(required, c.ManagedPrefix+suffix)
	}
	return validObjectS3BindingSecrets(c, c.ID, req.Secrets, required, optional)
}

// validObjectS3BindingSecrets checks that secrets are exactly the binding's
// required keys plus, all or none, its optional ones, each sealed and scoped
// to the binding.
func validObjectS3BindingSecrets(c ObjectS3Credential, bindingID string, secrets []AppSecret, required, optional []string) bool {
	want, maybe := map[string]bool{}, map[string]bool{}
	for _, key := range required {
		want[key] = true
	}
	for _, key := range optional {
		maybe[key] = true
	}
	optionals := 0
	for _, secret := range secrets {
		if secret.AccountID != c.AccountID || secret.AppID != c.ManagedAppID ||
			secret.Scope != c.ManagedScope || secret.ManagedObjectStorageCredentialID != bindingID ||
			len(secret.Ciphertext) == 0 || strings.TrimSpace(secret.Kid) == "" || secret.ValueHash == "" {
			return false
		}
		switch {
		case want[secret.Key]:
			delete(want, secret.Key)
		case maybe[secret.Key]:
			delete(maybe, secret.Key)
			optionals++
		default:
			return false
		}
	}
	return len(want) == 0 && (optionals == 0 || optionals == len(optional))
}

// ObjectS3KeylessConversionRequest converts a keyed compute binding to
// keyless in place (ADR-20261208152756 §1). Like a rotation it stages the
// current key as the hidden previous credential until the rolling refresh
// finishes; the binding gets a fresh key that is never delivered, and its two
// key secrets are replaced by Secrets: the credentials URL and, all or none,
// the AWS SDK defaults.
type ObjectS3KeylessConversionRequest struct {
	AccountID, BucketID, BindingID, WakeID string
	AccessKeyID, KID                       string
	SecretSealed                           []byte
	Secrets                                []AppSecret
}

// ObjectS3KeylessBindingStore converts compute bindings to keyless.
type ObjectS3KeylessBindingStore interface {
	ConvertObjectS3ComputeBindingToKeyless(context.Context, ObjectS3KeylessConversionRequest) (ObjectS3Credential, error)
}

func validObjectS3KeylessConversionRequest(req ObjectS3KeylessConversionRequest) bool {
	for _, id := range []string{req.AccountID, req.BucketID, req.BindingID, req.WakeID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return req.AccessKeyID != "" && req.KID != "" && len(req.SecretSealed) > 0 && len(req.Secrets) >= 1
}

// validateObjectS3KeylessConversionSecrets checks req's secrets against the
// binding it converts.
func validateObjectS3KeylessConversionSecrets(req ObjectS3KeylessConversionRequest, parent ObjectS3Credential) error {
	if parent.ManagedAppID == "" || parent.ManagedPrefix == "" || parent.ManagedScope == "" || parent.Keyless {
		return ErrConflict
	}
	if !validObjectS3BindingSecrets(parent, req.BindingID, req.Secrets, []string{parent.ManagedPrefix + api.ObjectStorageKeylessCredentialsURISuffix}, api.ObjectStorageKeylessAWSDefaults) {
		return ErrInvalidArgument
	}
	return nil
}

// objectS3KeyedSecretKeys are the binding variables a keyless conversion
// removes.
func objectS3KeyedSecretKeys(prefix string) []string {
	return []string{prefix + "_ACCESS_KEY_ID", prefix + "_SECRET_ACCESS_KEY"}
}

func validObjectS3CredentialRotationRequest(req ObjectS3CredentialRotationRequest) bool {
	for _, id := range []string{req.AccountID, req.BucketID, req.BindingID, req.WakeID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return req.AccessKeyID != "" && req.KID != "" && len(req.SecretSealed) > 0 && len(req.Secrets) == 2
}

func validObjectS3ComputeBindingRevokeRequest(accountID, bucketID, bindingID string) bool {
	for _, id := range []string{accountID, bucketID, bindingID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return true
}

func validateObjectS3CredentialRotationSecrets(req ObjectS3CredentialRotationRequest, parent ObjectS3Credential) error {
	if parent.ManagedAppID == "" || parent.ManagedPrefix == "" || parent.ManagedScope == "" {
		return ErrConflict
	}
	want := map[string]bool{
		parent.ManagedPrefix + "_ACCESS_KEY_ID":     true,
		parent.ManagedPrefix + "_SECRET_ACCESS_KEY": true,
	}
	for _, secret := range req.Secrets {
		if !want[secret.Key] || secret.AccountID != req.AccountID || secret.AppID != parent.ManagedAppID ||
			secret.Scope != parent.ManagedScope || secret.ManagedObjectStorageCredentialID != req.BindingID ||
			len(secret.Ciphertext) == 0 || strings.TrimSpace(secret.Kid) == "" || secret.ValueHash == "" {
			return ErrInvalidArgument
		}
		delete(want, secret.Key)
	}
	if len(want) != 0 {
		return ErrInvalidArgument
	}
	return nil
}

type ObjectS3CredentialRotationStore interface {
	StageObjectS3CredentialRotation(context.Context, ObjectS3CredentialRotationRequest) (ObjectS3Credential, error)
	PendingObjectS3CredentialRotation(context.Context, string, string, string) (string, error)
	// PendingObjectS3CredentialRotations maps each binding of one bucket with
	// a staged rotation to its wake ID, in one read.
	PendingObjectS3CredentialRotations(ctx context.Context, accountID, bucketID string) (map[string]string, error)
	StampObjectS3CredentialRotation(context.Context, string, string) error
	FinalizeObjectS3CredentialRotationsForApp(context.Context, string, string) error
}

// ObjectS3CredentialStore is kept separate from Store so unrelated daemon
// and test implementations do not need to understand the S3 data plane.
type ObjectS3CredentialStore interface {
	CreateObjectS3Credential(context.Context, ObjectS3Credential, int) (ObjectS3Credential, error)
	ListObjectS3Credentials(context.Context, string, string) ([]ObjectS3Credential, error)
	RevokeObjectS3Credential(context.Context, string, string, string) error
	ResolveObjectS3Credential(context.Context, string) (ObjectS3Credential, ObjectBucket, error)
	TouchObjectS3Credential(context.Context, string, time.Time) error
}

// ObjectS3CredentialRekeyStore is the maintenance-only surface used by the
// S3 gateway before it starts accepting traffic. The compare-and-swap reseal
// prevents concurrent gateway starts or revocation from restoring stale data.
type ObjectS3CredentialRekeyStore interface {
	ListObjectS3CredentialsForRekey(context.Context, int, string) ([]ObjectS3Credential, error)
	ResealObjectS3Credential(context.Context, string, string, string, []byte) error
}

// ObjectS3CredentialBindingStore is the lifecycle surface used by the
// compute-binding control plane. It is deliberately separate from the data
// plane interface so gateway fakes and integrations only need the credential
// operations they actually use.
type ObjectS3CredentialBindingStore interface {
	ObjectS3CredentialStore
	ObjectS3CredentialRotationStore
	CreateObjectS3ComputeBinding(context.Context, ObjectS3ComputeBindingCreateRequest) (ObjectS3Credential, error)
	RevokeObjectS3ComputeBinding(context.Context, string, string, string) (bool, error)
	GetObjectS3Credential(context.Context, string, string, string) (ObjectS3Credential, error)
}

func validObjectS3Credential(c ObjectS3Credential) bool {
	if c.URL != nil {
		return false // URL credentials must be admitted atomically with their receipt.
	}
	if c.ID == "" || c.AccountID == "" || c.BucketID == "" || c.AccessKeyID == "" || len(c.SecretSealed) == 0 || c.KID == "" || len(c.Label) < 1 || len(c.Label) > 64 {
		return false
	}
	if c.Status != ObjectS3CredentialStatusActive {
		return false
	}
	if c.ManagedAppID == "" && (c.ManagedScope != "" || c.ManagedPrefix != "") {
		return false
	}
	if c.ManagedAppID != "" && (c.ManagedScope == "" || c.ManagedPrefix == "") {
		return false
	}
	return validObjectBucketPermission(c.Permission)
}

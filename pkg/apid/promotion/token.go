package promotion

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type TokenWire struct {
	PostgresWriter        *WriterBinding                              `json:"postgres_writer,omitempty"`
	PostgresSchema        *api.ProjectPromotionPostgresSchemaManifest `json:"postgres_schema,omitempty"`
	BackupPolicyRevision  int64                                       `json:"backup_policy_revision,omitempty"`
	ReleaseSecrets        map[string]map[string]string                `json:"release_secrets,omitempty"`
	Workers               bool                                        `json:"workers,omitempty"`
	Migrate               bool                                        `json:"migrate,omitempty"`
	Verify                bool                                        `json:"verify,omitempty"`
	Version               int                                         `json:"v"`
	AccountID             string                                      `json:"account_id"`
	ProjectID             string                                      `json:"project_id"`
	ProjectSlug           string                                      `json:"project_slug"`
	FromEnvironment       string                                      `json:"from_environment"`
	ToEnvironment         string                                      `json:"to_environment"`
	FromConfigHash        string                                      `json:"from_config_hash"`
	ToConfigHash          string                                      `json:"to_config_hash"`
	FromReleaseSetID      string                                      `json:"from_release_set_id,omitempty"`
	ToReleaseSetID        string                                      `json:"to_release_set_id,omitempty"`
	SourceQualificationID string                                      `json:"source_qualification_id,omitempty"`
	SyncConfig            bool                                        `json:"sync_config,omitempty"`
	PromotionHash         string                                      `json:"promotion_hash"`
	IssuedAt              int64                                       `json:"issued_at"`
}

func DecodeToken(encoded string) (TokenWire, error) {
	var wire TokenWire
	if strings.TrimSpace(encoded) == "" {
		return wire, errors.New("empty promotion token")
	}
	var raw []byte
	var err error
	for _, encoding := range []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding,
	} {
		raw, err = encoding.DecodeString(encoded)
		if err == nil {
			break
		}
	}
	if err != nil {
		return wire, fmt.Errorf("promotion token base64: %w", err)
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return wire, fmt.Errorf("promotion token json: %w", err)
	}
	if wire.Version != 1 || wire.BackupPolicyRevision < 0 || wire.AccountID == "" || wire.ProjectID == "" || wire.ProjectSlug == "" ||
		wire.FromEnvironment == "" || wire.ToEnvironment == "" || wire.PromotionHash == "" {
		return wire, errors.New("promotion token is incomplete")
	}
	if wire.PostgresSchema != nil && (!wire.PostgresSchema.Valid() || wire.PostgresSchema.ProjectID != wire.ProjectID) {
		return wire, errors.New("promotion token has an invalid PostgreSQL schema manifest")
	}
	if wire.PostgresWriter != nil && !wire.PostgresWriter.Valid() {
		return wire, errors.New("promotion token has invalid PostgreSQL writer evidence")
	}
	return wire, nil
}

func SchemaHash(hash string, manifest *api.ProjectPromotionPostgresSchemaManifest) string {
	if manifest == nil {
		return hash
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("postgres-schema-v1\n"+hash+"\n"+manifest.Fingerprint())))
}

func TokenWithPostgresSchema(encoded string, manifest api.ProjectPromotionPostgresSchemaManifest) (string, error) {
	wire, err := DecodeToken(encoded)
	if err != nil {
		return "", err
	}
	wire.PostgresSchema = &manifest
	wire.PromotionHash = SchemaHash(wire.PromotionHash, &manifest)
	raw, err := json.Marshal(wire)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// TokenWithBackupPolicy binds the reviewed policy revision used to resume a
// previously admitted legacy promotion.
func TokenWithBackupPolicy(encoded string, revision int64) (string, error) {
	wire, err := DecodeToken(encoded)
	if err != nil {
		return "", err
	}
	wire.BackupPolicyRevision = revision
	raw, err := json.Marshal(wire)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// WriterBinding ties approval to the reviewed evidence selection and rehearsal run.
type WriterBinding struct {
	Evidence api.ProjectPromotionPostgresWriterEvidence `json:"evidence"`
	RunID    string                                     `json:"run_id"`
}

func (b WriterBinding) Valid() bool {
	id, err := uuid.Parse(b.RunID)
	return err == nil && id != uuid.Nil && id.String() == b.RunID && b.Evidence.Valid()
}

func WriterHash(hash string, binding *WriterBinding) string {
	if binding == nil {
		return hash
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("postgres-writer-v1\n"+hash+"\n"+binding.Evidence.Fingerprint()+"\n"+binding.RunID)))
}

func TokenWithPostgresWriter(encoded string, binding WriterBinding) (string, error) {
	wire, err := DecodeToken(encoded)
	if err != nil {
		return "", err
	}
	wire.PostgresWriter = &binding
	wire.PromotionHash = WriterHash(wire.PromotionHash, &binding)
	raw, err := json.Marshal(wire)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

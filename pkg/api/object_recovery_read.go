package api

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

const MaxObjectRecoveryReadExpirySeconds = 300
const MaxObjectRecoveryReadBytes = 1 << 30

// ObjectRecoveryReadProof selects a verified replication head. The control
// plane checks this selection against the current head and saved copy proof.
type ObjectRecoveryReadProof struct {
	PolicyID        string `json:"policy_id"`
	SourceVersionID string `json:"source_version_id"`
	ETag            string `json:"etag"`
	SHA256          string `json:"sha256"`
	SizeBytes       int64  `json:"size_bytes"`
}

func (p ObjectRecoveryReadProof) Valid() bool {
	digest, err := base64.StdEncoding.Strict().DecodeString(p.SHA256)
	return recoveryReadUUID(p.PolicyID) && recoveryReadUUID(p.SourceVersionID) && validStrongObjectETag(p.ETag) &&
		err == nil && len(digest) == 32 && base64.StdEncoding.EncodeToString(digest) == p.SHA256 &&
		p.SizeBytes >= 0 && p.SizeBytes <= MaxObjectRecoveryReadBytes
}

func recoveryReadUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

type ObjectRecoverySignRequest struct {
	ObjectSignRequest
	Recovery *ObjectRecoveryReadProof `json:"recovery,omitempty"`
}

func (r ObjectRecoverySignRequest) ValidRecoveryRead() bool {
	return r.Recovery != nil && r.Recovery.Valid() && r.Method == http.MethodGet && recoveryReadUUID(r.VersionID) &&
		r.ExpiresIn > 0 && r.ExpiresIn <= MaxObjectRecoveryReadExpirySeconds && r.IfMatch == "" && r.IfNoneMatch == "" &&
		r.PartNumber == nil && r.ChecksumMode == "" && !r.VerifyMultipart && r.ResumeRange == nil && r.PartResumeRange == nil
}

type ObjectRecoverySignedRequest struct {
	ObjectSignedRequest
	AuditID string `json:"audit_id"`
}

func (c *Client) SignReplicaRecoveryRead(ctx context.Context, slug, bucket string, req ObjectRecoverySignRequest) (ObjectRecoverySignedRequest, error) {
	var out ObjectRecoverySignedRequest
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/signed-url", req, &out)
	return out, err
}

// adr: 20261216183900
package object

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) CheckAgentUpload(b state.ObjectBucket, key string, size int64) error {
	if err := s.checkPrivateCreate(b); err != nil {
		return err
	}
	if size <= 0 || size > s.Host.ObjectStorage().MaxSinglePutBytes || !objectstorage.ValidRequestKey(key) || strings.HasPrefix(key, "postgres-backups/") {
		return objectstorage.ErrInvalid
	}
	return nil
}

// PutAgentObject keeps the write credential on the server. The gateway
// enforces the issuer's grant, quota, protection and create-only condition.
func (s *Service) PutAgentObject(r *http.Request, b state.ObjectBucket, key string, data []byte) (string, error) {
	size := int64(len(data))
	if err := s.CheckAgentUpload(b, key, size); err != nil {
		return "", err
	}
	principal, ok := httpkit.PrincipalFrom(r)
	if !ok || principal.Key == nil || principal.Key.AccountID != b.AccountID {
		return "", state.ErrNotFound
	}
	req := objectstorage.SignRequest{Method: http.MethodPut, Key: key, SizeBytes: &size, ContentType: "application/octet-stream", IfNoneMatch: "*", ExpiresIn: 60}
	if s.controlBucketBackend(b).SignedPutChecksumSHA256 {
		sum := sha256.Sum256(data)
		req.ChecksumSHA256 = base64.StdEncoding.EncodeToString(sum[:])
	}
	signed, err := s.issueBucketObjectCapability(r, b, req, state.ObjectBucketPermissionWrite, nil, false, nil)
	if err != nil {
		return "blocked", nil
	}
	if signed.Method != http.MethodPut || signed.Headers["If-None-Match"] != "*" {
		return "", objectstorage.ErrInvalid
	}
	resp, err := s.sendSignedObjectRequest(r.Context(), signed, &size, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return "uploaded", nil
	case http.StatusPreconditionFailed, http.StatusConflict:
		return "blocked", nil
	default:
		return "", objectstorage.ErrUnavailable
	}
}

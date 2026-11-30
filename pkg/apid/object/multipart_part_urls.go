package object

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) issueObjectMultipartPartURL(r *http.Request, b state.ObjectBucket, u state.ObjectMultipartUpload, req objectstorage.MultipartPartRequest) (objectstorage.SignedRequest, error) {
	store, ok := s.Host.Store().(state.ObjectMultipartURLCapabilityStore)
	if !ok {
		return objectstorage.SignedRequest{}, objectstorage.ErrConfiguration
	}
	size := req.SizeBytes
	sign, err := objectstorage.NormalizePublicSignRequest(objectstorage.SignRequest{Method: http.MethodPut, Key: u.Key, SizeBytes: &size, ExpiresIn: req.ExpiresIn}, s.Host.ObjectStorage().MaxPartBytes)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	sign.ExpiresIn = min(sign.ExpiresIn, int64(time.Until(u.ExpiresAt)/time.Second))
	if sign.ExpiresIn < 1 {
		return objectstorage.SignedRequest{}, state.ErrConflict
	}
	c, _, secret, err := s.prepareObjectURLCredentialWithLimit(r, b, sign, state.ObjectBucketPermissionWrite, s.Host.ObjectStorage().MaxPartBytes)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	c.URL.ReceiptID = ""
	c.URL.Multipart = &state.ObjectURLMultipartPart{UploadID: u.ID, PartNumber: req.PartNumber, ChecksumSHA256: req.Checksum.Value}
	if c.URL.ExpiresAt.After(u.ExpiresAt) {
		return objectstorage.SignedRequest{}, state.ErrConflict
	}
	now := c.URL.ExpiresAt.Add(-time.Duration(c.URL.Request.ExpiresIn) * time.Second)
	out, err := objectstorage.PresignPublicMultipartPart(r.Context(), s.Host.ObjectStorage().PublicEndpoint, s.Host.ObjectStorage().PublicRegion, b.Name, c.AccessKeyID, secret, objectstorage.SignRequest(c.URL.Request), *c.URL.Multipart, now)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	if _, err = store.IssueObjectMultipartURLCredential(r.Context(), c, u, s.Host.ObjectStorage().Accounting); err != nil {
		return objectstorage.SignedRequest{}, err
	}
	return out, nil
}

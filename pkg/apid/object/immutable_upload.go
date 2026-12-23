package object

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// SetBackupGatewayAddress configures the colocated S3 gateway for managed
// backup transfers. A blank address keeps the registered public endpoint.
func (s *Service) SetBackupGatewayAddress(address string) error {
	if address = strings.TrimSpace(address); address == "" {
		s.backupGateway = netip.AddrPort{}
		return nil
	}
	gateway, err := netip.ParseAddrPort(address)
	if err != nil || !gateway.Addr().IsLoopback() || gateway.Port() == 0 {
		return objectstorage.ErrConfiguration
	}
	s.backupGateway = gateway
	return nil
}

// CheckPrivateBackupBucket validates the current placement before the caller
// queues a dump. Each upload uses the bucket's current protection and quota.
func (s *Service) CheckPrivateBackupBucket(b state.ObjectBucket) error {
	return s.checkPrivateCreate(b)
}

func (s *Service) checkPrivateCreate(b state.ObjectBucket) error {
	if !s.ObjectStorageEnabled() {
		return ErrObjectStorageDisabled
	}
	if b.State != "ready" || b.PublicRead || b.ServeAt != "" {
		return objectstorage.ErrInvalid
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return err
	}
	return objectstorage.ValidateConditionalPut(backend.Provider, objectstorage.ObjectWriteConditions{IfNoneMatch: "*"})
}

// PutImmutableBackupObject streams an archive or manifest through Object
// Storage's signed gateway write path. Its create-only condition makes replay
// safe even if a provider committed a previous request whose response was lost.
// The upload body opens only after an existing archive has been ruled out.
func (s *Service) PutImmutableBackupObject(ctx context.Context, b state.ObjectBucket, key, mediaType, digest string, size int64, openBody func() (io.ReadCloser, error)) error {
	if err := s.CheckPrivateBackupBucket(b); err != nil {
		return err
	}
	if size <= 0 || !strings.HasPrefix(key, "postgres-backups/") {
		return objectstorage.ErrInvalid
	}
	if strings.HasSuffix(key, ".dump") {
		// A previous attempt may have committed the dump before manifest
		// delivery or settlement failed. Verify it before staging another PUT.
		if err := s.verifyExistingBackupObject(ctx, b, key, digest, size); !errors.Is(err, objectstorage.ErrNotFound) {
			return err
		}
	}
	if limit := s.Host.ObjectStorage().MaxSinglePutBytes; size > limit {
		return &state.ObjectStorageLimitError{Kind: "backup_single_put_bytes", Limit: limit, Observed: size, Cause: objectstorage.ErrInvalid}
	}
	body, err := openBody()
	if err != nil {
		return err
	}
	defer body.Close() //nolint:errcheck
	reader := &verifiedBackupBody{body: body, digest: digest, remaining: size, sum: sha256.New()}
	req := objectstorage.SignRequest{
		Method: http.MethodPut, Key: key, ContentType: mediaType, SizeBytes: &size,
		IfNoneMatch: "*", Metadata: map[string]string{"sha256": digest},
	}
	err = s.putBackupObject(ctx, b, req, reader)
	if err == nil {
		return nil
	}
	if ctx.Err() == nil && s.verifyExistingBackupObject(ctx, b, key, digest, size) == nil {
		return nil
	}
	return err
}

var errBackupIntegrity = errors.New("PostgreSQL backup object does not match its manifest")

type verifiedBackupBody struct {
	body      io.Reader
	digest    string
	remaining int64
	sum       hash.Hash
	verified  atomic.Bool
}

func (r *verifiedBackupBody) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n, err := r.body.Read(p[:min(int64(len(p)), r.remaining)])
	r.remaining -= int64(n)
	_, _ = r.sum.Write(p[:n])
	if r.remaining != 0 {
		return n, err
	}
	if err != nil && err != io.EOF {
		return 0, err
	}
	// Do not send a complete request body unless the verified length and
	// digest match. Reading one extra byte also checks the archive footer.
	var extra [1]byte
	if _, end := io.ReadFull(r.body, extra[:]); end != io.EOF || hex.EncodeToString(r.sum.Sum(nil)) != r.digest {
		return 0, errBackupIntegrity
	}
	r.verified.Store(true)
	return n, nil
}

func (s *Service) putBackupObject(ctx context.Context, b state.ObjectBucket, sign objectstorage.SignRequest, body *verifiedBackupBody) error {
	resp, err := s.backupObjectRequest(ctx, b, sign, state.ObjectBucketPermissionWrite, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return objectstorage.ErrUnavailable
	}
	if !body.verified.Load() {
		return errBackupIntegrity
	}
	return nil
}

func (s *Service) verifyExistingBackupObject(ctx context.Context, b state.ObjectBucket, key, digest string, size int64) error {
	sign := objectstorage.SignRequest{Method: http.MethodGet, Key: key}
	resp, err := s.backupObjectRequest(ctx, b, sign, state.ObjectBucketPermissionRead, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusNotFound {
		return objectstorage.ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return objectstorage.ErrUnavailable
	}
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return errBackupIntegrity
	}
	sum := sha256.New()
	read, err := io.Copy(sum, io.LimitReader(resp.Body, size+1))
	if err != nil || read != size || hex.EncodeToString(sum.Sum(nil)) != digest {
		return errBackupIntegrity
	}
	return nil
}

func (s *Service) backupObjectRequest(ctx context.Context, b state.ObjectBucket, sign objectstorage.SignRequest, permission string, body io.Reader) (*http.Response, error) {
	credential, receipt, secret, err := s.prepareObjectURLCredential((&http.Request{}).WithContext(ctx), b, sign, permission)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(sign.Key, ".dump") {
		credential.Label = state.ObjectPostgresBackupURLLabel
	}
	capability, err := s.issuePreparedObjectURL(ctx, b, credential, receipt, secret)
	if err != nil {
		return nil, err
	}
	return s.sendSignedObjectRequest(ctx, capability, sign.SizeBytes, body)
}

func (s *Service) sendSignedObjectRequest(ctx context.Context, signed objectstorage.SignedRequest, size *int64, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, body)
	if err != nil {
		return nil, objectstorage.ErrConfiguration
	}
	if s.backupGateway.IsValid() {
		// Only change the connection address. The gateway still verifies
		// the original signed Host, path, and query.
		req.Host = req.URL.Host
		req.URL.Host = s.backupGateway.String()
		req.URL.Scheme = "http"
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	if size != nil {
		req.ContentLength = *size
	}
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		// Transport errors can include the signed URL.
		return nil, objectstorage.ErrUnavailable
	}
	return resp, nil
}

// OpenBackupObject reads a scheduled backup through the same private bucket
// gateway as delivery. The verification worker supplies a pinned key.
func (s *Service) OpenBackupObject(ctx context.Context, b state.ObjectBucket, key string) (io.ReadCloser, error) {
	if err := s.CheckPrivateBackupBucket(b); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(key, "postgres-backups/") {
		return nil, objectstorage.ErrInvalid
	}
	sign := objectstorage.SignRequest{Method: http.MethodGet, Key: key}
	resp, err := s.backupObjectRequest(ctx, b, sign, state.ObjectBucketPermissionRead, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, objectstorage.ErrNotFound
	}
	return nil, objectstorage.ErrUnavailable
}

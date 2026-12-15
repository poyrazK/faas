package object

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

const objectDownloadPlanTTL = 10 * time.Minute

var (
	errObjectDownloadPlanExpired     = errors.New("object download plan expired")
	errObjectDownloadPlanUnavailable = errors.New("object download plan verification unavailable")
)

type objectDownloadPartClaims struct {
	Expires int64                       `json:"expires"`
	Range   state.ObjectURLDownloadPart `json:"range"`
}

func (s *Service) PlanBucketObjectDownload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var in api.ObjectDownloadPlanRequest
	if !decodeBucketRequest(w, r, &in) {
		return
	}
	req := objectstorage.SignRequest{Method: http.MethodGet, Key: in.Key, VersionID: in.VersionID, IfMatch: in.IfMatch, ChecksumMode: "ENABLED", VerifyMultipart: true}
	// A fresh plan for the current key discovers its ETag from the manifest.
	if !objectstorage.ValidRequestKey(in.Key) ||
		(in.VersionID != "" || in.IfMatch != "") && req.Validate(api.MaxObjectSinglePutBytes) != nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	b, store, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok || !s.AuthorizeBucketData(w, r, b, state.ObjectBucketPermissionRead) {
		return
	}
	backend := s.controlBucketBackend(b)
	if !backend.VerifiedMultipartDownloadSHA256 || !s.supportsSignedDownloadParts(b, provider, in.VersionID != "") {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	key := s.Host.HostHMACKey()
	if len(key) == 0 {
		BucketProblem(w, errObjectDownloadPlanUnavailable)
		return
	}
	nativeVersion, err := s.resolveSignedDownloadVersion(r.Context(), b, provider, in.Key, in.VersionID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	layout, err := s.multipartDownloadLayout(r.Context(), b, provider, req, nativeVersion)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if layout.etag == "" {
		// A branch-local miss can still be served through the gateway's
		// parent read-through. Let the caller try its guarded whole GET.
		if overlays, ok := store.(state.ObjectBucketOverlayStore); ok && nativeVersion == "" {
			if _, err := overlays.ObjectBucketOverlay(r.Context(), b.ID); err == nil {
				BucketProblem(w, objectstorage.ErrUnsupported)
				return
			} else if !errors.Is(err, state.ErrNotFound) {
				BucketProblem(w, err)
				return
			}
		}
		BucketProblem(w, objectstorage.ErrNotFound)
		return
	}
	if layout.manifest == nil || nativeVersion == "" && layout.nativeVersion != "" {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	if in.VersionID == "" {
		req.IfMatch = layout.etag
	}
	expires := time.Now().UTC().Add(objectDownloadPlanTTL).Truncate(time.Second)
	proofs := make([]string, len(layout.manifest.Parts))
	var offset int64
	for i, part := range layout.manifest.Parts {
		claims := objectDownloadPartClaims{Expires: expires.Unix(), Range: state.ObjectURLDownloadPart{
			Offset: offset, SizeBytes: part.SizeBytes, ObjectSizeBytes: layout.size, PartsCount: int32(len(proofs)),
		}}
		req.PartNumber = &part.PartNumber
		proofs[i] = sealObjectDownloadPartProof(key, b, req, nativeVersion, claims)
		offset += part.SizeBytes
	}
	_, batchRecovery := s.Host.Store().(state.ObjectDownloadURLRecoveryStore)
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectDownloadPlan{
		ETag: layout.etag, VersionID: in.VersionID, SizeBytes: layout.size,
		Manifest: *layout.manifest, PartProofs: proofs, ExpiresAt: expires, BatchRecovery: batchRecovery,
		PartRangeRetries: s.supportsDownloadPartRange(b),
	})
}

func (s *Service) supportsDownloadPartRange(bucket state.ObjectBucket) bool {
	_, canClaim := s.Host.Store().(state.ObjectURLDownloadClaimStore)
	return canClaim && s.controlBucketBackend(bucket).ResumableVerifiedDownloads
}

func (s *Service) resolveSignedDownloadVersion(ctx context.Context, bucket state.ObjectBucket, provider objectstorage.Provider, key, publicVersion string) (string, error) {
	if publicVersion == "" {
		return "", nil
	}
	if _, capable := provider.(objectstorage.VersionReadPresigner); !capable {
		return "", objectstorage.ErrUnsupported
	}
	return s.resolveImmutableDownloadVersion(ctx, bucket, key, publicVersion)
}

func (s *Service) resolveImmutableDownloadVersion(ctx context.Context, bucket state.ObjectBucket, key, publicVersion string) (string, error) {
	if publicVersion == "" {
		return "", nil
	}
	refs, capable := s.Host.Store().(state.ObjectVersionReferenceStore)
	if !capable {
		return "", objectstorage.ErrUnavailable
	}
	version, err := refs.ResolveObjectVersion(ctx, bucket.AccountID, bucket.ID, key, publicVersion)
	if err != nil {
		return "", err
	}
	if version == "" || version == "null" {
		return "", objectstorage.ErrUnavailable
	}
	return version, nil
}

func (s *Service) supportsSignedDownloadParts(bucket state.ObjectBucket, provider objectstorage.Provider, versioned bool) bool {
	if !s.Host.ObjectStorage().SignedPartDownloadsEnabled {
		return false
	}
	if versioned {
		return objectstorage.SupportsVersionedMultipartPartRead(provider) && s.controlBucketBackend(bucket).VerifiedMultipartDownloadSHA256
	}
	return objectstorage.SupportsOwnedMultipartPartProof(provider)
}

func sealObjectDownloadPartProof(key []byte, bucket state.ObjectBucket, request objectstorage.SignRequest, nativeVersion string, claims objectDownloadPartClaims) string {
	payload, _ := json.Marshal(claims)
	tag := objectDownloadPartMAC(key, bucket, request, nativeVersion, payload)
	return objectDownloadPartKeyID(key) + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(tag)
}

func verifyObjectDownloadPartProof(key []byte, bucket state.ObjectBucket, request objectstorage.SignRequest, nativeVersion, proof string, now time.Time) (*state.ObjectURLDownloadPart, error) {
	if request.PartNumber == nil || len(proof) > api.MaxObjectDownloadPartProofBytes {
		return nil, objectstorage.ErrInvalid
	}
	keyID, signed, hasKeyID := strings.Cut(proof, ".")
	encodedPayload, encodedTag, separated := strings.Cut(signed, ".")
	payload, payloadErr := base64.RawURLEncoding.DecodeString(encodedPayload)
	tag, tagErr := base64.RawURLEncoding.DecodeString(encodedTag)
	id, idErr := base64.RawURLEncoding.DecodeString(keyID)
	if !hasKeyID || !separated || idErr != nil || len(id) != 12 || payloadErr != nil || tagErr != nil || len(tag) != sha256.Size {
		return nil, objectstorage.ErrInvalid
	}
	// A different API host may have issued the proof. Only the originating
	// key can authorize use of its layout without another provider check.
	if len(key) == 0 || keyID != objectDownloadPartKeyID(key) {
		return nil, errObjectDownloadPlanUnavailable
	}
	if !hmac.Equal(tag, objectDownloadPartMAC(key, bucket, request, nativeVersion, payload)) {
		return nil, objectstorage.ErrInvalid
	}
	var claims objectDownloadPartClaims
	if json.Unmarshal(payload, &claims) != nil || !claims.Range.Valid() || claims.Range.SizeBytes == 0 ||
		*request.PartNumber > claims.Range.PartsCount {
		return nil, objectstorage.ErrInvalid
	}
	if claims.Expires <= now.Unix() {
		return nil, errObjectDownloadPlanExpired
	}
	return &claims.Range, nil
}

func objectDownloadPartKeyID(key []byte) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("gregale/object-download-part/key-id/v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:12])
}

func objectDownloadPartMAC(key []byte, bucket state.ObjectBucket, request objectstorage.SignRequest, nativeVersion string, payload []byte) []byte {
	scope, _ := json.Marshal([]string{
		bucket.AccountID, bucket.ID, bucket.BackendFingerprint, bucket.PhysicalName, request.Key,
		request.IfMatch, request.VersionID, nativeVersion, strconv.FormatInt(int64(*request.PartNumber), 10),
	})
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("gregale/object-download-part/v1\x00"))
	_, _ = mac.Write(scope)
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

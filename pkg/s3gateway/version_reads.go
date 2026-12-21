package s3gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) publicVersionHeader(w http.ResponseWriter, r *http.Request, req requestContext, key, native string, marker bool) bool {
	id, ok := h.publicObjectVersionID(w, r, req, key, native, marker)
	if ok && id != "" {
		w.Header().Set("X-Amz-Version-Id", id)
	}
	return ok
}

func (h *Handler) publicObjectVersionID(w http.ResponseWriter, r *http.Request, req requestContext, key, native string, marker bool) (string, bool) {
	if native == "" {
		return "", true
	}
	st, ok := h.store.(state.ObjectVersionReferenceStore)
	if !ok {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), api.ObjectUploadSettlementTimeout)
	defer cancel()
	refs, err := st.RecordObjectVersions(ctx, req.bucket.AccountID, req.bucket.ID, []state.ObjectVersionIdentity{{Key: key, ProviderVersionID: native, DeleteMarker: marker}})
	if err != nil || len(refs) != 1 || !validReturnedVersionIdentity(refs[0], key, native) {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return "", false
	}
	return refs[0].ID, true
}

func (h *Handler) resolveReadVersion(w http.ResponseWriter, r *http.Request, req requestContext, key string) (string, bool) {
	if !r.URL.Query().Has("versionId") {
		return "", true
	}
	st, ok := h.store.(state.ObjectVersionReferenceStore)
	if _, capable := req.provider.(objectstorage.VersionReadPresigner); !ok || !capable {
		h.unsupported(w, r, req.requestID)
		return "", false
	}
	id := r.URL.Query().Get("versionId")
	native, err := st.ResolveObjectVersion(r.Context(), req.bucket.AccountID, req.bucket.ID, key, id)
	if errors.Is(err, state.ErrNotFound) {
		writeS3Error(w, http.StatusNotFound, "NoSuchVersion", "The specified version does not exist.", r.URL.Path, req.requestID)
		return "", false
	}
	if err != nil {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return "", false
	}
	return native, true
}

func (h *Handler) presignGatewayRead(r *http.Request, req requestContext, key, native string) (objectstorage.SignedRequest, error) {
	mode := checksumMode(r)
	if req.readPartNumber != 0 {
		presigner, ok := req.provider.(objectstorage.ObjectPartReadPresigner)
		if !ok {
			return objectstorage.SignedRequest{}, objectstorage.ErrUnsupported
		}
		return presigner.PresignObjectPartRead(r.Context(), req.bucket.PhysicalName, r.Method, key, native, req.readPartNumber, mode == "ENABLED", 60)
	}
	if req.credential.URL != nil && req.credential.URL.Request.ResumeRange != nil {
		// The client verifies ranged bytes against the previously checked part manifest.
		mode = ""
	}
	if native != "" {
		presigner := req.provider.(objectstorage.VersionReadPresigner)
		signed, err := presigner.PresignVersionRead(r.Context(), req.bucket.PhysicalName, r.Method, key, native, mode == "ENABLED", 60)
		if mode == "ENABLED" && errors.Is(err, objectstorage.ErrUnsupported) {
			// Same rule as current-version reads: S3 permits a successful
			// response without a checksum when none is available. AWS SDKs send
			// x-amz-checksum-mode: ENABLED on every GET by default, so refusing
			// here made every SDK version read 501 on GCS (H9-143).
			return presigner.PresignVersionRead(r.Context(), req.bucket.PhysicalName, r.Method, key, native, false, 60)
		}
		return signed, err
	}
	return presignChecksumRead(r.Context(), req.provider, req.bucket.PhysicalName, r.Method, key, mode)
}

func (h *Handler) prepareGatewayRead(r *http.Request, req requestContext, key, native string) (*http.Request, error) {
	signed, err := h.presignGatewayRead(r, req, key, native)
	if err != nil {
		return nil, err
	}
	upstream, err := http.NewRequestWithContext(r.Context(), r.Method, signed.URL, nil)
	if err != nil {
		return nil, objectstorage.ErrUnavailable
	}
	for name, value := range signed.Headers {
		upstream.Header.Set(name, value)
	}
	if u := req.credential.URL; req.readPartNumber != 0 || u != nil && (u.Request.ChecksumMode != "" || u.Request.PartResumeRange != nil || u.JobArtifact != nil) {
		// Preserve the provider's wire bytes and disable automatic transport decoding.
		upstream.Header.Set("Accept-Encoding", "identity")
	}
	for _, name := range []string{"Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		if value := r.Header.Get(name); value != "" {
			upstream.Header.Set(name, value)
		}
	}
	return upstream, nil
}

func (h *Handler) verifySignedReadResponse(w http.ResponseWriter, r *http.Request, req requestContext, response *http.Response) bool {
	capability := req.credential.URL
	if capability == nil || capability.DownloadPart == nil && capability.Request.ChecksumMode == "" && capability.Request.IfMatch == "" {
		return true
	}
	if etag := capability.Request.IfMatch; etag != "" && (len(response.Header.Values("ETag")) != 1 || response.Header.Get("ETag") != etag) {
		writeS3Error(w, http.StatusPreconditionFailed, "PreconditionFailed", "The selected object changed before download.", r.URL.Path, req.requestID)
		return false
	}
	if expected := capability.DownloadPart; expected != nil {
		if resume := capability.Request.PartResumeRange; resume != nil {
			ranges := response.Header.Values("Content-Range")
			if expected.AllowsResumeRange(*resume) && !response.Uncompressed && response.StatusCode == http.StatusPartialContent &&
				response.ContentLength == resume.Size() && len(ranges) == 1 && ranges[0] == resume.ContentRangeHeader(expected.ObjectSizeBytes) {
				return true
			}
			writeS3Error(w, http.StatusBadGateway, "InvalidRangeResponse", "Storage did not return the signed part range.", r.URL.Path, req.requestID)
			return false
		}
		actual, ok := objectstorage.ObjectMultipartPartRange(response.Header, response.StatusCode, response.ContentLength)
		if !response.Uncompressed && ok && actual == *expected {
			return true
		}
		writeS3Error(w, http.StatusBadGateway, "InvalidRangeResponse", "Storage did not return the signed object part.", r.URL.Path, req.requestID)
		return false
	}
	if capability.Request.ChecksumMode == "" {
		if response.StatusCode == http.StatusOK && !response.Uncompressed && response.Header.Get("Content-Range") == "" {
			return true
		}
		writeS3Error(w, http.StatusBadGateway, "InvalidObjectResponse", "Storage did not return the selected object bytes.", r.URL.Path, req.requestID)
		return false
	}
	encoding := response.Header.Get("Content-Encoding")
	identity := !response.Uncompressed && len(response.Header.Values("Content-Encoding")) <= 1 &&
		(encoding == "" || strings.EqualFold(encoding, "identity"))
	if resume := req.credential.URL.Request.ResumeRange; resume != nil {
		if identity && response.StatusCode == http.StatusPartialContent &&
			len(response.Header.Values("Content-Range")) == 1 && response.Header.Get("Content-Range") == resume.ContentRangeHeader() &&
			response.ContentLength == resume.SizeBytes-resume.Offset {
			return true
		}
		writeS3Error(w, http.StatusBadGateway, "InvalidRangeResponse", "Storage did not return the signed download range.", r.URL.Path, req.requestID)
		return false
	}
	checksum := response.Header.Get("X-Amz-Checksum-Sha256")
	kind := response.Header.Get("X-Amz-Checksum-Type")
	validChecksum := objectchecksum.ValidPart("SHA256", checksum) && (kind == "" || kind == objectchecksum.FullObject)
	if req.credential.URL.Request.VerifyMultipart {
		// Checksum syntax and uniqueness have already been checked by validReadChecksumHeaders.
		validChecksum = kind == objectchecksum.Composite && checksum != ""
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Range") != "" || !identity || !validChecksum {
		writeS3Error(w, http.StatusNotImplemented, "NotImplemented", "A complete SHA-256 download is unavailable for this object.", r.URL.Path, req.requestID)
		return false
	}
	return true
}

func (h *Handler) downloadVersionHeaders(w http.ResponseWriter, r *http.Request, req requestContext, key, expected string, response *http.Response) bool {
	native, err := objectstorage.ProviderReadVersionHeader(req.provider, response)
	if err != nil {
		h.providerError(w, r, req, err, key)
		return false
	}
	markerValue := response.Header.Get("X-Amz-Delete-Marker")
	marker := markerValue == "true"
	if markerValue != "" && markerValue != "true" && markerValue != "false" || len(response.Header.Values("X-Amz-Version-Id")) > 1 || len(response.Header.Values("X-Amz-Delete-Marker")) > 1 || marker && (native == "" || expected == "" && response.StatusCode != http.StatusNotFound || expected != "" && response.StatusCode != http.StatusMethodNotAllowed) {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return false
	}
	success := response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
	// The mutable null version can be served by an unversioned backend that
	// omits version response headers. The signed request still selects null.
	if success && !marker && expected == "null" && native == "" {
		native = "null"
	}
	if expected != "" && (native != "" && native != expected || (success || marker) && native != expected) {
		h.providerError(w, r, req, objectstorage.ErrUnavailable, key)
		return false
	}
	if success || marker || response.StatusCode == http.StatusNotModified || response.StatusCode == http.StatusPreconditionFailed {
		if !h.publicVersionHeader(w, r, req, key, native, marker) {
			return false
		}
		if native == "" && expected != "" {
			w.Header().Set("X-Amz-Version-Id", r.URL.Query().Get("versionId"))
		}
	}
	if marker {
		w.Header().Set("X-Amz-Delete-Marker", "true")
		if expected != "" && response.StatusCode == http.StatusMethodNotAllowed {
			if value := response.Header.Get("Last-Modified"); value != "" {
				w.Header().Set("Last-Modified", value)
			}
			writeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "The specified version is a delete marker.", r.URL.Path, req.requestID)
			return false
		}
	}
	if expected != "" && response.StatusCode == http.StatusNotFound {
		writeS3Error(w, http.StatusNotFound, "NoSuchVersion", "The specified version does not exist.", r.URL.Path, req.requestID)
		return false
	}
	return true
}

func validReturnedVersionIdentity(v state.ObjectVersionIdentity, key, native string) bool {
	return v.Key == key && v.ProviderVersionID == native && state.ValidObjectVersionID(v.ID) && (v.ID == "null") == (native == "null")
}

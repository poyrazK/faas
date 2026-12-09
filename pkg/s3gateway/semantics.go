package s3gateway

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func writeConditions(r *http.Request) objectstorage.ObjectWriteConditions {
	return objectstorage.ObjectWriteConditions{IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}
}
func presignConditionalPut(ctx context.Context, p objectstorage.Provider, bucket string, r objectstorage.SignRequest, c objectstorage.ObjectWriteConditions) (objectstorage.SignedRequest, error) {
	if c.IfMatch == "" && c.IfNoneMatch == "" {
		return p.Presign(ctx, bucket, r)
	}
	signer, ok := p.(objectstorage.ConditionalObjectPresigner)
	if !ok {
		return objectstorage.SignedRequest{}, objectstorage.ErrUnsupported
	}
	return signer.PresignConditionalPut(ctx, bucket, r, c)
}

// checksumMode is the request's x-amz-checksum-mode in upper case. S3 matches
// the value case-insensitively, and the AWS CRT transfer client (the AWS CLI's
// default for `aws s3 cp`) sends "enabled".
func checksumMode(r *http.Request) string {
	return strings.ToUpper(headerOrQueryValue(r, "x-amz-checksum-mode"))
}

func presignChecksumRead(ctx context.Context, p objectstorage.Provider, bucket, method, key, mode string) (objectstorage.SignedRequest, error) {
	if mode == "ENABLED" {
		if signer, ok := p.(objectstorage.ObjectChecksumReadPresigner); ok {
			return signer.PresignChecksumRead(ctx, bucket, method, key, 60)
		}
	}
	// S3 permits a successful response without a checksum when the object has none.
	return objectstorage.PresignObjectRead(ctx, p, bucket, method, key, 60)
}
func isCleanupRequest(r *http.Request, q url.Values, hasBucket, hasKey bool) bool {
	if !hasBucket {
		return false
	}
	if hasKey && r.Method == http.MethodGet && ((q.Has("retention") && queryKeysOnly(q, "retention", "versionId")) || (q.Has("legal-hold") && queryKeysOnly(q, "legal-hold", "versionId"))) {
		return true
	}
	if !hasKey && q.Has("object-lock") && len(q["object-lock"]) == 1 && q.Get("object-lock") == "" && queryKeysOnly(q, "object-lock") {
		return r.Method == http.MethodGet
	}
	if !hasKey && q.Has("encryption") && len(q["encryption"]) == 1 && q.Get("encryption") == "" && queryKeysOnly(q, "encryption") {
		return r.Method == http.MethodGet || r.Method == http.MethodDelete
	}
	if hasKey && r.Method == http.MethodDelete && q.Has("tagging") {
		return q.Get("tagging") == "" && queryKeysOnly(q, "tagging", "versionId")
	}
	return hasKey && r.Method == http.MethodDelete && (len(q) == 0 || q.Get("uploadId") != "" && queryKeysOnly(q, "uploadId")) || !hasKey && r.Method == http.MethodPost && q.Has("delete") && queryKeysOnly(q, "delete")
}
func (h *Handler) validateRequestSemantics(w http.ResponseWriter, r *http.Request, req requestContext, hasKey bool, q url.Values) bool {
	mode := checksumMode(r)
	readQuery := len(q) == 0 || q.Has("versionId") && queryKeysOnly(q, "versionId") || len(q) == 1 && q.Has("partNumber")
	if mode != "" && (mode != "ENABLED" || !hasKey || (r.Method != http.MethodGet && r.Method != http.MethodHead) || !readQuery) {
		h.unsupported(w, r, req.requestID)
		return false
	}
	c := writeConditions(r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !c.Empty() {
		if !c.Valid() {
			writeS3Error(w, http.StatusBadRequest, "InvalidArgument", "The conditional write headers are invalid.", r.URL.Path, req.requestID)
			return false
		}
		if hasKey && r.Method == http.MethodPost && q.Get("uploadId") != "" && queryKeysOnly(q, "uploadId") {
			if _, ok := req.provider.(objectstorage.ConditionalMultipartCompleter); ok {
				return true
			}
		} else if hasKey && r.Method == http.MethodPut && len(q) == 0 && r.Header.Get("X-Amz-Copy-Source") == "" {
			if _, ok := req.provider.(objectstorage.ConditionalObjectPresigner); ok {
				return true
			}
		}
		h.unsupported(w, r, req.requestID)
		return false
	}
	return true
}

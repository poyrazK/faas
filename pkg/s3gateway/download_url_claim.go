package s3gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) claimDownloadURL(w http.ResponseWriter, r *http.Request, req requestContext) state.ObjectURLDownloadClaimStore {
	claims, ok := h.store.(state.ObjectURLDownloadClaimStore)
	deadline, bounded := r.Context().Deadline()
	if !ok || !bounded {
		writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "The download URL could not be claimed.", r.URL.Path, req.requestID)
		return nil
	}
	if err := claims.ClaimObjectURLDownload(r.Context(), req.credential.ID, time.Until(deadline)); err != nil {
		if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrOrgAccessRevoked) {
			writeS3Error(w, http.StatusForbidden, "AccessDenied", "The download URL was already used or is no longer valid.", r.URL.Path, req.requestID)
		} else {
			writeS3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", "The download URL could not be claimed.", r.URL.Path, req.requestID)
		}
		return nil
	}
	return claims
}

func (h *Handler) finishDownloadURL(ctx context.Context, claims state.ObjectURLDownloadClaimStore, req requestContext) {
	// Release on both completed and interrupted streams, including when the
	// client has disconnected. The claim deadline recovers abandoned slots.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectMutationObservationTimeout)
	defer cancel()
	if err := claims.FinishObjectURLDownload(ctx, req.credential.ID); err != nil {
		h.log.Warn("release S3 download URL claim", "request_id", req.requestID, "error", err)
	}
}

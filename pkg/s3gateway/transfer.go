package s3gateway

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// One budget covers reading/staging and the provider request. Socket deadlines
// interrupt a stalled body read; cancellation also stops upstream forwarding.
// The daemon's server uses the same bound as a fallback for HTTP middleware
// which does not expose ResponseController's deadline operations.
func (h *Handler) setTransferDeadlines(w http.ResponseWriter, ctx context.Context) {
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(api.ObjectUploadSettlementTimeout))
}

func (h *Handler) setTransferBody(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil && r.Body != http.NoBody {
		ctx := r.Context()
		deadline, _ := ctx.Deadline()
		r.Body = newProgressBody(w, h.transfers.ReadCloser(ctx, r.Body, objectstorage.TransferUpload), deadline)
	}
}

func (h *Handler) transferClient(credential state.ObjectS3Credential) *http.Client {
	if !credential.PostgresBackupURL() || h.client.Timeout == 0 || h.client.Timeout >= api.ObjectPostgresBackupTransferTimeout {
		return h.client
	}
	client := *h.client
	client.Timeout = api.ObjectPostgresBackupTransferTimeout
	return &client
}

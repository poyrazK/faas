package sandboxdata

// Browser profile saves (ADR-20261128180713 §2). browser-profile:save has
// the session's node save the browser profile a read_write session holds
// now, rather than at hand-back or close, and answers once the save is the
// profile's current one.

import (
	"context"
	"net/http"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
)

func (h *Handler) browserProfileSave(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	dialCtx, cancel := context.WithTimeout(r.Context(), nodeDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, c.NodeID)
	cancel()
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Node unreachable",
			"the node running this session is not reachable"))
		return
	}
	defer func() { _ = closer.Close() }()
	resp, err := client.SaveSandboxBrowserProfile(r.Context(), &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: c.InstanceID, SandboxId: c.SandboxID})
	if err != nil {
		api.WriteProblem(w, browserProfileSaveProblem(err))
		return
	}
	writeJSON(w, http.StatusOK, api.SaveSandboxBrowserProfileResponse{Bytes: resp.GetBytes(), SHA256: resp.GetSha256()})
}

// browserProfileSaveProblem maps a save failure like a persist's; a save
// the node could not copy, seal or record is worth retrying.
func browserProfileSaveProblem(err error) *api.Problem {
	if p, ok := grpcerr.FromStatus(err); ok && p != nil && (p.Code == api.CodeBrowserProfileUnavailable || p.Code == api.CodeDesktopProfileUnavailable) {
		p.Status = http.StatusServiceUnavailable
		return p
	}
	return persistProblem(err)
}

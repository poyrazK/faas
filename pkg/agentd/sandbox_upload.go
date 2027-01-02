package agentd

// adr: 20270101090000 §3 — what sessions send to the internet.

import (
	"context"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxOutcomeUploadLimit: the node booted the session without its upload
// limit.
const sandboxOutcomeUploadLimit = "upload_limit_unavailable"

// reportsUpload: a web-mode session's upload is counted when it has a limit,
// or for every one with the switch on.
func (s *Sandboxes) reportsUpload(network string, limitMB int) bool {
	return network == api.SandboxNetworkWeb && (s.scfg.UploadLimit || limitMB > 0)
}

func uploadLimitBytes(mb int) int64 { return int64(mb) << 20 }

// recordUpload stores what the node counted. A failed write is repaired by
// the next report, and the node holds the limit either way.
func (s *Sandboxes) recordUpload(ctx context.Context, ss *session, u *scheddpb.SandboxRunUpload) {
	if err := s.store.RecordSandboxUpload(ctx, ss.claim.ID, ss.claim.LeaseToken, u.GetSentBytes(), u.GetLimitReached(), s.now()); err != nil && ctx.Err() == nil {
		s.log.Warn("agentd: record sandbox upload failed", "sandbox_id", ss.claim.ID, "err", err)
	}
}

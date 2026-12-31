package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxBucketCredential handles POST /v1/sandbox-buckets/credential, which
// the nodes' gateways call with a one-time ticket (ADR-20261231182920 §3). It
// stays on when new folders are switched off: running sessions keep theirs.
func (s *server) sandboxBucketCredential(w http.ResponseWriter, r *http.Request) {
	if s.sandboxAPI == nil {
		api.WriteProblem(w, api.ErrSandboxBucketsDisabled())
		return
	}
	s.sandboxAPI.BucketCredential(w, r)
}

func (s *server) issueSandboxBucketCredential(ctx context.Context, g agentstore.SandboxBucketGrant) (sandboxbucket.Credential, error) {
	return s.object.IssueSandboxBucketCredential(ctx, object.SandboxBucketCredentialRequest{AccountID: g.AccountID, SandboxID: g.SandboxID,
		InstanceID: g.Instance, BucketID: g.BucketID, Bucket: g.Bucket, KeyPrefix: g.KeyPrefix}, time.Now())
}

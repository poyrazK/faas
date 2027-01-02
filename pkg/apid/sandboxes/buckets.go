package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CanReadStorage reports whether the caller may read the account's buckets
// through a sandbox (ADR-20261231182920 §2).
func CanReadStorage(r *http.Request, acct state.Account) bool {
	return CanAccessLinkedApp(r, acct) && middleware.HasScope(r, api.ScopesStorageReadSurface...)
}

func bucketAccessDenied() *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox bucket access denied",
		"a sandbox that reads a bucket requires personal account access and the apps:read and storage:read scopes")
}

// bucketAccess admits the buckets a session reads as folders.
func bucketAccess(r *http.Request, acct state.Account, body *createBody, a *agentstore.SandboxAdmission) *api.Problem {
	if len(body.Buckets) == 0 {
		return nil
	}
	if limit := api.SandboxBucketMountsMax[acct.Plan.PlanIndex()]; len(body.Buckets) > limit {
		return api.ErrAgentLimit(acct.Plan, "SandboxBucketMountsMax", limit, len(body.Buckets))
	}
	if a.TenantID != "" || !CanReadStorage(r, acct) {
		return bucketAccessDenied()
	}
	buckets, problem := api.NormalizeSandboxBuckets(body.Buckets, body.Volumes)
	if problem != nil {
		return problem
	}
	a.Buckets = buckets
	a.BucketsIssuerKeyID = bucketsIssuerKeyID(r)
	return nil
}

// bucketsIssuerKeyID is the key that grants a session its buckets. Unlike
// creatorKeyID it names the `gregale login` key too, so that revoking it ends
// the reads; only a console session has none.
func bucketsIssuerKeyID(r *http.Request) string {
	if _, key, _ := middleware.AccountFromContext(r); key != nil {
		return key.ID
	}
	return ""
}

// bucketStoreProblem maps the store's refusals of a bucket, nil for any other
// error.
func bucketStoreProblem(err error) *api.Problem {
	var bucket *agentstore.SandboxBucketError
	switch {
	case errors.As(err, &bucket):
		return api.ErrSandboxBucketNotFound(bucket.App, bucket.Environment, bucket.Bucket)
	case errors.Is(err, agentstore.ErrSandboxBucketAttached):
		return bucketAccessDenied()
	}
	return nil
}

// bucketsView shows the default scope as production.
func bucketsView(in []api.SandboxBucket) []api.SandboxBucket {
	var out []api.SandboxBucket
	for _, b := range in {
		b.Environment = api.SandboxPrivateEnvironmentName(b.Environment)
		out = append(out, b)
	}
	return out
}

// BucketTicketStore uses up the tickets gateways write. A Store without it
// serves no bucket folders.
type BucketTicketStore interface {
	RedeemSandboxBucketTicket(ctx context.Context, ticketSHA256 []byte) (agentstore.SandboxBucketGrant, error)
}

// BucketCredential handles POST /v1/sandbox-buckets/credential: a node's
// gateway exchanges a ticket, which it alone can write, for a credential to
// read one folder of one session (ADR-20261231182920 §3). The ticket is the
// only authorization, so an unknown one learns nothing.
func (h *Handler) BucketCredential(w http.ResponseWriter, r *http.Request) {
	store, ok := h.Store.(BucketTicketStore)
	if !ok || h.IssueBucketCredential == nil {
		api.WriteProblem(w, api.ErrSandboxBucketsDisabled())
		return
	}
	grant, err := store.RedeemSandboxBucketTicket(r.Context(), sandboxbucket.Hash(r.Header.Get(sandboxbucket.TicketHeader)))
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Ticket refused", "the bucket ticket is unknown, used or expired"))
		return
	}
	if err != nil {
		api.WriteProblem(w, httpkit.CustomerCapacityProblem(h.Log, "sandbox.bucket.ticket", "Bucket access unavailable",
			"the bucket ticket could not be read", "retry shortly", err))
		return
	}
	credential, err := h.IssueBucketCredential(r.Context(), grant)
	if err != nil {
		api.WriteProblem(w, httpkit.CustomerCapacityProblem(h.Log, "sandbox.bucket.credential", "Bucket access unavailable",
			"the bucket credential could not be issued", "retry shortly", err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, credential)
}

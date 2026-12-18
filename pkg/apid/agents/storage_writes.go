// adr: 20261216183900
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	storageSignRoute   = "POST /v1/apps/{slug}/buckets/{bucket}/signed-url"
	storageDeleteRoute = "POST /v1/apps/{slug}/buckets/{bucket}/objects/deletions"
)

type storagePlan struct {
	Review   string `json:"review_id"`
	Status   string `json:"status"`
	Approval bool   `json:"requires_approval"`
	Summary  string `json:"summary"`
	Bucket   string `json:"bucket_id"`
	Key      string `json:"key"`
	Size     int64  `json:"size_bytes"`
	Digest   string `json:"sha256,omitempty"`
	Artifact string `json:"artifact_id,omitempty"`
	Version  string `json:"version_id,omitempty"`
	ETag     string `json:"etag,omitempty"`
}

// Use the source argument even on replays that never load the file.
func (a storageArgs) upload() bool { return a.Content != "" || a.Artifact != "" }

func (h *Handler) storageArtifact(ctx context.Context, g CallbackToken, c *CallbackCaller, id string) (agentstore.Artifact, error) {
	s := h.artifactStore()
	owner, problem := h.artifactOwner(ctx, g)
	if s == nil || problem != nil {
		return agentstore.Artifact{}, state.ErrNotFound
	}
	out, err := s.AgentArtifact(ctx, agentstore.ArtifactRequest{
		Operation: "get", ID: id, Owner: owner, IssuedAt: g.IssuedAt, Plan: c.Account.Plan, ReadPostgres: canReadPostgresData(ctx),
	})
	if err != nil || out.Queued || len(out.Artifacts) != 1 {
		return agentstore.Artifact{}, state.ErrNotFound
	}
	// A temporary handoff grant cannot authorize a durable copy.
	f := out.Artifacts[0]
	if !f.Owned || f.ID != id || !h.now().Before(f.ExpiresAt) || f.Bytes <= 0 || f.Bytes > api.AgentArtifactMaxBytes || !storageReviewID.MatchString(f.SHA256) {
		return agentstore.Artifact{}, state.ErrNotFound
	}
	return f, nil
}

func (h *Handler) planStorage(ctx context.Context, g CallbackToken, c *CallbackCaller, app state.App, a storageArgs) (storagePlan, error) {
	s := c.Storage
	b, err := s.Bucket(ctx, app, a.Bucket, true)
	p := storagePlan{Status: "planned", Approval: true, Bucket: a.Bucket, Key: a.Key, Version: a.Version}
	if err != nil || b.ID != a.Bucket || b.PublicRead || b.ServeAt != "" {
		return p, state.ErrNotFound
	}
	if a.upload() {
		if a.Artifact != "" {
			f, err := h.storageArtifact(ctx, g, c, a.Artifact)
			if err != nil {
				return p, err
			}
			p.Artifact, p.Size, p.Digest = f.ID, f.Bytes, f.SHA256
			p.Summary = fmt.Sprintf("Copy artifact %s to %s / %s / %s (%d bytes). No overwrite. SHA-256 %s", f.ID, app.Slug, b.Name, a.Key, p.Size, p.Digest)
		} else {
			p.Size, p.Digest = int64(len(a.data)), agentartifacts.Digest(a.data)
			p.Summary = fmt.Sprintf("Create %s / %s / %s (%d bytes, application/octet-stream). No overwrite. SHA-256 %s", app.Slug, b.Name, a.Key, p.Size, p.Digest)
		}
		if err := s.CheckUpload(b, a.Key, p.Size); err != nil {
			return p, err
		}
	} else {
		head, err := s.Head(ctx, app, b.ID, a.target())
		if err != nil || head.ObjectSyncHeadTarget != a.target() || head.Status != api.ObjectSyncHeadObserved || head.SizeBytes == nil || *head.SizeBytes < 0 || head.ETag == "" {
			return p, state.ErrNotFound
		}
		p.Size, p.ETag = *head.SizeBytes, head.ETag
		p.Summary = fmt.Sprintf("Permanently delete %s / %s / %s version %s (%d bytes). An older version may become visible.", app.Slug, b.Name, a.Key, a.Version, p.Size)
	}
	raw, _ := json.Marshal([]any{"hosted-storage-review-v1", app.ID, app.Slug, b.ID, b.Name, b.BackendID, b.BackendFingerprint, b.PhysicalName, p})
	hash := sha256.Sum256(raw)
	p.Review = hex.EncodeToString(hash[:])
	return p, nil
}

func (p storagePlan) approvalReason() string {
	if len(p.Summary) <= api.MaxAgentReasonChars {
		return p.Summary
	}
	// The request path identifies the app and bucket. Keep the exact key,
	// source or version, and integrity information visible in the reason.
	switch {
	case p.Artifact != "":
		return fmt.Sprintf("Copy artifact %s to key %s (%d bytes). No overwrite. SHA-256 %s", p.Artifact, p.Key, p.Size, p.Digest)
	case p.Digest != "":
		return fmt.Sprintf("Create key %s (%d bytes, application/octet-stream). No overwrite. SHA-256 %s", p.Key, p.Size, p.Digest)
	default:
		return fmt.Sprintf("Permanently delete key %s version %s (%d bytes). An older version may become visible.", p.Key, p.Version, p.Size)
	}
}

func (h *Handler) storageWrite(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller, app state.App, a storageArgs) (any, error) {
	org, err := c.personalProduction(ctx, app, g)
	if err != nil {
		return nil, err
	}
	route, suffix := storageDeleteRoute, "/objects/deletions"
	if a.upload() {
		route, suffix = storageSignRoute, "/signed-url"
	}
	if !c.Observe(ctx, app, route) {
		return nil, state.ErrNotFound
	}
	if inv.Operation == planObjectUpload || inv.Operation == planArtifactUpload || inv.Operation == planObjectDeletion {
		return h.planStorage(ctx, g, c, app, a)
	}
	want := c.Production.approval(g, org, inv.ID, "hosted-storage-approval-v1")
	if a.Approval != "" {
		if a.Approval == want.ID {
			return nil, state.ErrInvalidArgument
		}
		want.ID = a.Approval
	}
	want.Method, want.Path = http.MethodPost, "/v1/apps/"+app.Slug+"/buckets/"+a.Bucket+suffix
	// The review binds the exact placement, contents and before-state. Also
	// bind the supplied source directly so a consumed replay cannot swap it.
	var source any = sha256.Sum256(a.data)
	if a.Artifact != "" {
		source = a.Artifact
	}
	raw, _ := json.Marshal([]any{"hosted-storage-write-v1", want.ID, want.KeyID, want.AccountID, org, app.ID, app.Slug, inv.Operation,
		a.Bucket, a.Key, a.Version, source, a.Review, g.EndpointID, g.ThreadID, g.IssuedAt.UTC().Format(time.RFC3339Nano), g.ExpiresAt.UTC().Format(time.RFC3339Nano)})
	hash := sha256.Sum256(raw)
	want.BodySHA256 = hash[:]
	return h.submitStorage(ctx, g, c, app, a, want, route)
}

func (h *Handler) submitStorage(ctx context.Context, g CallbackToken, c *CallbackCaller, app state.App, a storageArgs, want state.AgentApproval, route string) (any, error) {
	var plan storagePlan
	check := func() *api.Problem {
		current, err := h.planStorage(ctx, g, c, app, a)
		if err != nil || current.Review != a.Review {
			return api.NewProblem(409, "review_changed", "Review required", "Check the bucket, object and grant before replanning.")
		}
		if a.Approval != "" && a.Artifact != "" {
			// Only an approved resume reads bytes. Recheck ownership and placement
			// after I/O, then dispatch this exact buffer once approval is consumed.
			data, err := agentartifacts.Read(ctx, h.Files, g.AccountID, a.Artifact, current.Digest)
			if err != nil || int64(len(data)) != current.Size {
				return api.NewProblem(409, "review_changed", "Review required", "Could not verify the reviewed artifact.")
			}
			if live, err := h.planStorage(ctx, g, c, app, a); err != nil || live.Review != current.Review {
				return api.NewProblem(409, "review_changed", "Review required", "Check the artifact and destination before replanning.")
			}
			a.data = data
		}
		plan = current
		return nil
	}
	if a.Approval == "" {
		return c.Production.propose(ctx, want, func(request *state.AgentApproval) *api.Problem {
			if p := check(); p != nil {
				return p
			}
			request.Reason = plan.approvalReason()
			return nil
		})
	}
	if _, err := c.Storage.Bucket(ctx, app, a.Bucket, true); err != nil {
		return nil, err
	}
	return h.resumeProduction(ctx, g, c, app, want, productionWrite{
		route: route, check: check,
		progress: func() (any, error) { return a.storageResult(ctx, c.Storage, app, want, false), nil },
		execute:  func() (any, error) { return a.storageResult(ctx, c.Storage, app, want, true), nil },
	})
}

// A consumed approval can only look up an existing deletion. A lost upload
// response is ambiguous even if the key now exists.
func (a storageArgs) storageResult(ctx context.Context, s StorageAccess, app state.App, want state.AgentApproval, execute bool) map[string]string {
	out := map[string]string{"approval_id": want.ID, "status": "unknown"}
	if a.upload() {
		if execute && len(a.data) > 0 {
			status, err := s.Upload(ctx, app, a.Bucket, a.Key, a.data)
			if err == nil && (status == "uploaded" || status == "blocked") {
				out["status"] = status
			}
		}
		if out["status"] == "unknown" {
			out["hint"] = "Inspect the object before proposing another upload."
		}
		return out
	}
	id := uuid.UUID(want.BodySHA256[:16])
	id[6], id[8] = (id[6]&15)|0x80, (id[8]&63)|0x80
	req := api.ObjectDeletionRequest{ID: id.String(), Key: a.Key, VersionID: a.Version}
	var receipt api.ObjectDeletion
	var err error
	if execute {
		receipt, err = s.Delete(ctx, app, a.Bucket, req)
	} else {
		receipt, err = s.Receipt(ctx, app, a.Bucket, req.ID)
	}
	out["deletion_id"] = req.ID
	if err == nil && receipt.ID == req.ID && receipt.BucketID == a.Bucket && receipt.Key == a.Key && receipt.Selector == a.Version {
		out["status"] = receipt.State
	}
	return out
}

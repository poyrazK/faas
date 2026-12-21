// adr: 20261217094200
package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) importStorageObject(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller, app state.App, a storageArgs) *api.Problem {
	path, valid := artifactPath(a.Path)
	s := h.artifactStore()
	unavailable := func() *api.Problem {
		return h.answerTool(ctx, g, inv, "Object import unavailable. Use a private bucket grant, an object up to 8 MiB and a live sandbox in this thread.")
	}
	if s == nil || !valid || strings.HasPrefix(a.Key, "postgres-backups/") {
		return unavailable()
	}
	owner, problem := h.artifactOwner(ctx, g)
	if problem != nil {
		return problem
	}
	source, _ := json.Marshal([]string{app.ID, a.Bucket, a.Key, a.Version})
	in := agentstore.ArtifactRequest{Owner: owner, IssuedAt: g.IssuedAt, Plan: c.Account.Plan, CallID: inv.ID,
		ID: agentartifacts.Digest(source), SessionID: a.Session, Path: path}
	err := s.ImportBucketObject(ctx, in, func(ctx context.Context, id string) (api.AgentArtifactReceipt, error) {
		r, err := h.stageObjectImport(ctx, c.Storage, app, a, id, api.AgentArtifactMaxBytes)
		if errors.Is(err, agentstore.ErrObjectImportTooLarge) {
			return api.AgentArtifactReceipt{}, state.ErrNotFound
		}
		return r, err
	})
	var limit *agentstore.LimitError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentstore.ErrArtifactConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Object import call ID reused", "Retry the original arguments or start a new call.")
	case errors.Is(err, state.ErrNotFound), errors.Is(err, agentstore.ErrNotFound):
		return unavailable()
	case errors.As(err, &limit):
		return h.answerTool(ctx, g, inv, limit.Error())
	default:
		return api.ErrCapacity("could not stage the object import")
	}
}

func (h *Handler) stageObjectImport(ctx context.Context, s StorageAccess, app state.App, a storageArgs, id string, limit int64) (api.AgentArtifactReceipt, error) {
	b, err := s.Bucket(ctx, app, a.Bucket, false)
	if err != nil || b.ID != a.Bucket || b.PublicRead || b.ServeAt != "" {
		return api.AgentArtifactReceipt{}, state.ErrNotFound
	}
	data, err := s.ReadObject(ctx, app, a.Bucket, a.target(), limit)
	if errors.Is(err, state.ErrInvalidArgument) || int64(len(data)) > limit {
		return api.AgentArtifactReceipt{}, agentstore.ErrObjectImportTooLarge
	}
	if err != nil {
		return api.AgentArtifactReceipt{}, err
	}
	if err := h.Files.Put(ctx, agentartifacts.Key(app.AccountID, id), bytes.NewReader(data)); err != nil {
		return api.AgentArtifactReceipt{}, err
	}
	return api.AgentArtifactReceipt{Bytes: int64(len(data)), SHA256: agentartifacts.Digest(data)}, nil
}

package outbound

// Search by meaning (ADR-20261218233807 amendment 13): apid asks for the
// vectors of context files and search queries; these workers claim them and
// embed the texts through the integration the package names. The calls run in
// process, so the integration's caps, guardrails and accounting apply.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

// AIUsageCallerContextSearch aggregates the embedding calls of agent context
// search.
const AIUsageCallerContextSearch = "context_search"

// Kinds of text to embed.
const (
	AgentContextEmbedFile  = "file"
	AgentContextEmbedQuery = "query"
)

// Why a text has no vector.
const (
	embedErrUnavailable = "agent_context_embedding_integration_unavailable"
	embedErrCallFailed  = "agent_context_embedding_call_failed"
)

// AgentContextEmbeddingText is one text to embed.
type AgentContextEmbeddingText struct{ SHA256, Text string }

// AgentContextEmbeddingJob is claimed texts of one integration and model.
type AgentContextEmbeddingJob struct {
	Kind, AccountID, IntegrationID, Model string
	Texts                                 []AgentContextEmbeddingText
}

// AgentContextEmbedding is one text's vectors.
type AgentContextEmbedding struct {
	SHA256     string
	Dimensions int
	Lines      []int32
	Vectors    []byte
}

// AgentContextEmbeddingStore hands texts to the workers.
type AgentContextEmbeddingStore interface {
	ClaimAgentContextEmbeddings(ctx context.Context, kind string) (AgentContextEmbeddingJob, bool, error)
	FinishAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, done []AgentContextEmbedding) error
	// FailAgentContextEmbeddings ends the texts with code, or, unless final,
	// lets them be tried again.
	FailAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, code string, final bool) error
}

// AgentContextEmbeddingWorker embeds texts of one kind, so that indexing a
// package never holds up a search.
type AgentContextEmbeddingWorker struct {
	Store    AgentContextEmbeddingStore
	Handler  *Handler
	Kind     string
	Wake     <-chan struct{}
	Interval time.Duration
	Log      *slog.Logger
}

// Run embeds until ctx ends.
func (w *AgentContextEmbeddingWorker) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		processed, err := w.ProcessOne(ctx)
		if err != nil && ctx.Err() == nil && w.Log != nil {
			w.Log.Warn("outboundd: agent context embedding", "kind", w.Kind, "err", err)
		}
		if processed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.Wake:
		case <-time.After(interval):
		}
	}
}

// ProcessOne embeds at most one claim. One cut short by ctx stays claimed
// until its lease ends.
func (w *AgentContextEmbeddingWorker) ProcessOne(ctx context.Context) (bool, error) {
	job, ok, err := w.Store.ClaimAgentContextEmbeddings(ctx, w.Kind)
	if err != nil || !ok {
		return false, err
	}
	callCtx, cancel := context.WithTimeout(ctx, (api.AgentContextEmbedLeaseSeconds-30)*time.Second)
	defer cancel()
	done, code, final := w.embed(callCtx, job)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if code != "" {
		return true, w.Store.FailAgentContextEmbeddings(ctx, job, code, final)
	}
	return true, w.Store.FinishAgentContextEmbeddings(ctx, job, done)
}

func (w *AgentContextEmbeddingWorker) embed(ctx context.Context, job AgentContextEmbeddingJob) (done []AgentContextEmbedding, code string, final bool) {
	integration, err := w.Handler.Resolver.Integration(ctx, job.IntegrationID)
	if err != nil || !internalAllowed(integration, internalPrincipal{accountID: job.AccountID}) ||
		!slices.Contains(api.OutboundAISemanticCacheEmbeddingProviders, integration.AIProvider) {
		return nil, embedErrUnavailable, true
	}
	var inputs []string
	var owner []int // the text each input is a chunk of
	for i, t := range job.Texts {
		done = append(done, AgentContextEmbedding{SHA256: t.SHA256})
		if job.Kind == AgentContextEmbedQuery {
			inputs, owner = append(inputs, t.Text), append(owner, i)
			continue
		}
		for _, c := range agentcontext.ChunkText([]byte(t.Text)) {
			inputs, owner = append(inputs, c.Text), append(owner, i)
			done[i].Lines = append(done[i].Lines, int32(c.Line), int32(c.EndLine)) //nolint:gosec // bounded by the file size limit.
		}
	}
	for start := 0; start < len(inputs); start += api.AgentContextEmbedBatchChunks {
		batch := inputs[start:min(start+api.AgentContextEmbedBatchChunks, len(inputs))]
		vectors, err := w.call(ctx, integration, job, batch)
		if err != nil {
			return nil, embedErrCallFailed, false
		}
		for i, v := range vectors {
			d := &done[owner[start+i]]
			if d.Dimensions != 0 && d.Dimensions != len(v) {
				return nil, embedErrCallFailed, false
			}
			d.Dimensions = len(v)
			d.Vectors = append(d.Vectors, agentcontext.Quantize(v)...)
		}
	}
	return done, "", false
}

func (w *AgentContextEmbeddingWorker) call(ctx context.Context, integration Integration, job AgentContextEmbeddingJob, inputs []string) ([][]float32, error) {
	body, err := json.Marshal(map[string]any{"model": job.Model, "input": inputs})
	if err != nil {
		return nil, err
	}
	translation, err := translateEmbeddingsRequest(integration, "/v1/embeddings", "", body, job.Model)
	if err != nil {
		return nil, err
	}
	call := w.Handler.internalCall(ctx, internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerContextSearch}, integration.ID,
		replayAttempt{path: translation.path, rawQuery: translation.rawQuery, body: translation.body, translator: translation.translator,
			model: job.Model, maxResponse: api.AgentContextEmbedResponseMaxBytes}, api.AgentContextEmbedCallTimeoutSeconds*time.Second)
	if !call.succeeded() {
		return nil, errors.New("outbound: the embedding call failed")
	}
	return embeddingVectors(call.body, len(inputs))
}

// embeddingVectors reads an OpenAI embeddings list of n vectors, by index.
func embeddingVectors(body []byte, n int) ([][]float32, error) {
	var list struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Data) != n {
		return nil, errors.New("outbound: the embedding response does not hold a vector for each text")
	}
	out := make([][]float32, n)
	for _, d := range list.Data {
		if d.Index < 0 || d.Index >= n || out[d.Index] != nil || len(d.Embedding) == 0 || len(d.Embedding) > api.OutboundAISemanticCacheMaxDimensions {
			return nil, errors.New("outbound: the embedding response has an unusable vector")
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}

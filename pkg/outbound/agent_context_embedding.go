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
	"maps"
	"slices"
	"sync"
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
	// ClaimAgentContextEmbeddings leaves out the busy accounts.
	ClaimAgentContextEmbeddings(ctx context.Context, kind string, busy []string) (AgentContextEmbeddingJob, bool, error)
	FinishAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, done []AgentContextEmbedding) error
	// FailAgentContextEmbeddings ends the texts with code, or, unless final,
	// lets them be tried again.
	FailAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob, code string, final bool) error
	// ReleaseAgentContextEmbeddings gives back texts that were not sent. It
	// does not count as a try.
	ReleaseAgentContextEmbeddings(ctx context.Context, job AgentContextEmbeddingJob) error
}

// EmbeddingAccounts are the accounts whose texts the workers of one kind
// embed now. Each has one worker at most, so a provider that answers slowly
// holds up its own account and no other.
type EmbeddingAccounts struct {
	mu   sync.Mutex
	busy map[string]bool
}

// embeddingClaimTimeout ends a claim that hangs, as others wait for it.
const embeddingClaimTimeout = 10 * time.Second

func (a *EmbeddingAccounts) claim(ctx context.Context, s AgentContextEmbeddingStore, kind string) (AgentContextEmbeddingJob, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, embeddingClaimTimeout)
	defer cancel()
	job, ok, err := s.ClaimAgentContextEmbeddings(ctx, kind, slices.Collect(maps.Keys(a.busy)))
	if err == nil && ok {
		if a.busy == nil {
			a.busy = map[string]bool{}
		}
		a.busy[job.AccountID] = true
	}
	return job, ok, err
}

func (a *EmbeddingAccounts) done(accountID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.busy, accountID)
}

// AgentContextEmbeddingWorker embeds texts of one kind, so that indexing a
// package never holds up a search.
type AgentContextEmbeddingWorker struct {
	Store   AgentContextEmbeddingStore
	Handler *Handler
	Kind    string
	// Busy is shared by the workers of the kind.
	Busy     *EmbeddingAccounts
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
	job, ok, err := w.Busy.claim(ctx, w.Store, w.Kind)
	if err != nil || !ok {
		return false, err
	}
	defer w.Busy.done(job.AccountID)
	callCtx, cancel := context.WithTimeout(ctx, (api.AgentContextEmbedLeaseSeconds-30)*time.Second)
	defer cancel()
	out := w.embed(callCtx, job)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	// A call that failed costs only the texts that were in it.
	if len(out.done) > 0 {
		err = w.Store.FinishAgentContextEmbeddings(ctx, job, out.done)
	}
	if job.Texts = out.failed; len(job.Texts) > 0 {
		err = errors.Join(err, w.Store.FailAgentContextEmbeddings(ctx, job, out.code, out.final))
	}
	if job.Texts = out.unsent; len(job.Texts) > 0 {
		err = errors.Join(err, w.Store.ReleaseAgentContextEmbeddings(ctx, job))
	}
	return true, err
}

// embedOutcome sorts a job's texts: done, failed with code, and not sent
// because a call before theirs failed.
type embedOutcome struct {
	done           []AgentContextEmbedding
	failed, unsent []AgentContextEmbeddingText
	code           string
	final          bool
}

func (w *AgentContextEmbeddingWorker) embed(ctx context.Context, job AgentContextEmbeddingJob) embedOutcome {
	integration, err := w.Handler.Resolver.Integration(ctx, job.IntegrationID)
	if err != nil || !internalAllowed(integration, internalPrincipal{accountID: job.AccountID}) ||
		!slices.Contains(api.OutboundAISemanticCacheEmbeddingProviders, integration.AIProvider) {
		return embedOutcome{failed: job.Texts, code: embedErrUnavailable, final: true}
	}
	var done []AgentContextEmbedding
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
		if err == nil {
			err = addVectors(done, owner[start:], vectors)
		}
		if err != nil {
			return failedBatch(job.Texts, done, owner, start, start+len(batch))
		}
	}
	return embedOutcome{done: done}
}

func addVectors(done []AgentContextEmbedding, owner []int, vectors [][]float32) error {
	for i, v := range vectors {
		d := &done[owner[i]]
		if d.Dimensions != 0 && d.Dimensions != len(v) {
			return errors.New("outbound: the vectors of one text have different lengths")
		}
		d.Dimensions = len(v)
		d.Vectors = append(d.Vectors, agentcontext.Quantize(v)...)
	}
	return nil
}

// failedBatch sorts the texts when the call with inputs start to end failed.
func failedBatch(texts []AgentContextEmbeddingText, done []AgentContextEmbedding, owner []int, start, end int) embedOutcome {
	out := embedOutcome{code: embedErrCallFailed}
	for i, t := range texts {
		first := slices.Index(owner, i)
		last := first
		for last >= 0 && last+1 < len(owner) && owner[last+1] == i {
			last++
		}
		switch {
		case last < start: // Also a blank text, which has no input.
			out.done = append(out.done, done[i])
		case first >= end:
			out.unsent = append(out.unsent, t)
		default:
			out.failed = append(out.failed, t)
		}
	}
	return out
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
	timeout := api.AgentContextEmbedCallTimeoutSeconds * time.Second
	if job.Kind == AgentContextEmbedQuery {
		timeout = api.AgentContextEmbedQueryCallTimeoutS * time.Second // The search has given up by then.
	}
	call := w.Handler.internalCall(ctx, internalPrincipal{accountID: job.AccountID, caller: AIUsageCallerContextSearch}, integration.ID,
		replayAttempt{path: translation.path, rawQuery: translation.rawQuery, body: translation.body, translator: translation.translator,
			model: job.Model, maxResponse: api.AgentContextEmbedResponseMaxBytes}, timeout)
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

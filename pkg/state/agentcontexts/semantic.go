package agentcontexts

// Search by meaning (ADR-20261218233807 amendment 13). apid asks for the
// vectors of files and queries here; outboundd's embedding workers fill them
// in, because only it can call a customer's AI integration.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// ErrEmbeddingIntegration means the integration is not one of the account's
// whose provider has embeddings.
var ErrEmbeddingIntegration = errors.New("agentcontexts: not an AI integration of the account with embeddings")

const (
	embedFile  = "file"
	embedQuery = "query"
	embedDone  = "done"
	// queryPoll is how often a search looks for its query's vector.
	queryPoll = 25 * time.Millisecond
)

// PutSemanticSearch turns search by meaning on for a package and asks for
// the vectors of its live version, again for those that failed.
func (s *Store) PutSemanticSearch(ctx context.Context, accountID, name string, req api.AgentContextSemanticSearchRequest) (api.AgentContextSemanticSearch, error) {
	pkg, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextSemanticSearch{}, err
	}
	if !api.ValidOutboundAIEmbeddingModel(req.Model) {
		return api.AgentContextSemanticSearch{}, invalid("", "model must name an embedding model")
	}
	with, err := id(req.IntegrationID)
	if err != nil {
		return api.AgentContextSemanticSearch{}, ErrEmbeddingIntegration
	}
	provider, err := s.q.EmbeddingIntegration(ctx, s.pool, sqlc.EmbeddingIntegrationParams{ID: with, AccountID: acct})
	if err = notFound(err); errors.Is(err, ErrNotFound) || err == nil && !slices.Contains(api.OutboundAISemanticCacheEmbeddingProviders, provider) {
		return api.AgentContextSemanticSearch{}, ErrEmbeddingIntegration
	}
	if err != nil {
		return api.AgentContextSemanticSearch{}, err
	}
	if err := s.q.PutSemanticSearch(ctx, s.pool, sqlc.PutSemanticSearchParams{PackageID: pkg.ID, AccountID: acct, IntegrationID: with, Model: req.Model}); err != nil {
		return api.AgentContextSemanticSearch{}, err
	}
	return s.semanticSearch(ctx, accountID, name, pkg.ID, true)
}

// SemanticSearch returns a package's search by meaning and how much of its
// live version has vectors.
func (s *Store) SemanticSearch(ctx context.Context, accountID, name string) (api.AgentContextSemanticSearch, error) {
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextSemanticSearch{}, err
	}
	return s.semanticSearch(ctx, accountID, name, pkg.ID, false)
}

func (s *Store) semanticSearch(ctx context.Context, accountID, name string, pkgID pgtype.UUID, request bool) (api.AgentContextSemanticSearch, error) {
	row, err := s.q.GetSemanticSearch(ctx, s.pool, pkgID)
	if err != nil {
		return api.AgentContextSemanticSearch{}, notFound(err)
	}
	out := api.AgentContextSemanticSearch{Package: name, IntegrationID: idString(row.IntegrationID), Model: row.Model, CreatedAt: row.CreatedAt.Time}
	res, err := s.Resolve(ctx, accountID, name, 0)
	if errors.Is(err, ErrNotFound) {
		return out, nil // No live version yet.
	}
	if err != nil {
		return out, err
	}
	shas, truncated := embeddedFiles(res)
	out.Files, out.Truncated = len(shas), truncated
	if request {
		if err := s.requestEmbeddings(ctx, row, embedFile, "", shas, 0); err != nil {
			return out, err
		}
	}
	states, err := s.q.EmbeddingStates(ctx, s.pool, sqlc.EmbeddingStatesParams{IntegrationID: row.IntegrationID, Model: row.Model, Kind: embedFile, Shas: shas})
	for _, e := range states {
		switch e.State {
		case embedDone:
			out.Indexed++
		case "failed":
			out.Failed++
			out.ErrorCode = e.ErrorCode
		}
	}
	return out, err
}

// DeleteSemanticSearch turns search by meaning off. The vectors stay until
// the sweep, so turning it on again soon costs nothing.
func (s *Store) DeleteSemanticSearch(ctx context.Context, accountID, name string) error {
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteSemanticSearch(ctx, s.pool, pkg.ID)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// embeddedFiles are the digests of a resolution's files within
// api.AgentContextEmbedBytesMax, each once.
func embeddedFiles(res api.AgentContextResolution) (shas []string, truncated bool) {
	total := 0
	for _, f := range res.Files {
		if slices.Contains(shas, f.SHA256) {
			continue
		}
		if total+f.Size > api.AgentContextEmbedBytesMax {
			truncated = true
			continue
		}
		total += f.Size
		shas = append(shas, f.SHA256)
	}
	return shas, truncated
}

func (s *Store) requestEmbeddings(ctx context.Context, p sqlc.AgentContextSemanticSearch, kind, query string, shas []string, retrySeconds int32) error {
	n, err := s.q.RequestEmbeddings(ctx, s.pool, sqlc.RequestEmbeddingsParams{IntegrationID: p.IntegrationID, Model: p.Model, Kind: kind,
		AccountID: p.AccountID, Query: query, Shas: shas, RetrySeconds: retrySeconds})
	if err != nil || n == 0 {
		return err
	}
	return s.q.NotifyEmbedding(ctx, s.pool, kind)
}

// Semantic is what a search by meaning found.
type Semantic struct {
	Hits []agentcontext.SemanticHit
	// Ran is false when the query has no vector: keywords answer alone.
	Ran bool
	// Indexing means some files have no vector yet.
	Indexing bool
}

// comparing bounds how many packages' vectors a process holds at once: each can
// take tens of megabytes, and the gateway that looks up rules has 512 MB.
var comparing = make(chan struct{}, api.AgentContextComparisonsMax)

// NearestChunks finds the chunks of a resolution nearest to query. It answers
// ErrNotFound for a package without search by meaning. Missing vectors are
// asked for: a search waits for its query's until ctx ends, and never for a
// file's.
func (s *Store) NearestChunks(ctx context.Context, accountID string, res api.AgentContextResolution, query string) (Semantic, error) {
	acct, err := id(accountID)
	if err != nil {
		return Semantic{}, err
	}
	p, err := s.q.SemanticSearchByName(ctx, s.pool, sqlc.SemanticSearchByNameParams{AccountID: acct, Name: res.Root.Name})
	if err != nil {
		return Semantic{}, notFound(err)
	}
	shas, _ := embeddedFiles(res)
	if err := s.requestEmbeddings(ctx, p, embedFile, "", shas, api.AgentContextEmbedFileRetrySeconds); err != nil {
		return Semantic{}, err
	}
	vector, err := s.queryVector(ctx, p, query)
	if err != nil {
		return Semantic{}, err
	}
	if vector == nil {
		states, err := s.q.EmbeddingStates(ctx, s.pool, sqlc.EmbeddingStatesParams{IntegrationID: p.IntegrationID, Model: p.Model, Kind: embedFile, Shas: shas})
		done := 0
		for _, e := range states {
			if e.State == embedDone {
				done++
			}
		}
		return Semantic{Indexing: done < len(shas)}, err
	}
	select {
	case comparing <- struct{}{}:
		defer func() { <-comparing }()
	case <-ctx.Done():
		return Semantic{}, ctx.Err()
	}
	rows, err := s.q.FileVectors(ctx, s.pool, sqlc.FileVectorsParams{IntegrationID: p.IntegrationID, Model: p.Model, Shas: shas})
	if err != nil {
		return Semantic{}, err
	}
	out := Semantic{Ran: true, Indexing: len(rows) < len(shas)}
	vectors := make(map[string]sqlc.FileVectorsRow, len(rows))
	for _, r := range rows {
		vectors[r.Sha256] = r
	}
	files := make([]agentcontext.FileVectors, 0, len(res.Files))
	for _, f := range res.Files {
		if v, ok := vectors[f.SHA256]; ok {
			files = append(files, agentcontext.FileVectors{Path: f.Path, Dimensions: int(v.Dimensions), Lines: v.Lines, Vectors: v.Vectors})
		}
	}
	out.Hits = agentcontext.Nearest(vector, files, api.AgentContextSearchSemanticHitsMax)
	return out, nil
}

// queryVector returns the query's vector, or nil when it failed or did not
// come within api.AgentContextEmbedQueryWaitMS.
func (s *Store) queryVector(ctx context.Context, p sqlc.AgentContextSemanticSearch, query string) ([]byte, error) {
	query = strings.Join(strings.Fields(query), " ")
	sum := sha256.Sum256([]byte(query))
	sha := hex.EncodeToString(sum[:])
	if err := s.requestEmbeddings(ctx, p, embedQuery, query, []string{sha}, api.AgentContextEmbedQueryRetrySeconds); err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(api.AgentContextEmbedQueryWaitMS * time.Millisecond); ; {
		row, err := s.q.QueryVector(ctx, s.pool, sqlc.QueryVectorParams{IntegrationID: p.IntegrationID, Model: p.Model, Sha256: sha})
		if err != nil {
			return nil, err
		}
		if row.State == embedDone {
			return row.Vectors, nil
		}
		if row.State != "pending" || time.Now().After(deadline) {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(queryPoll):
		}
	}
}

// SweepEmbeddings removes vectors that no search used for a while.
func (s *Store) SweepEmbeddings(ctx context.Context, now time.Time, batch int) (int64, error) {
	return s.q.SweepEmbeddings(ctx, s.pool, sqlc.SweepEmbeddingsParams{Batch: int32(batch),
		QueryCutoff: pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextEmbedQueryRetentionDays), Valid: true},
		FileCutoff:  pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextEmbedFileRetentionDays), Valid: true}})
}

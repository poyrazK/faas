package agentcontexts

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// SemanticStore is the search by meaning part of the store
// (ADR-20261218233807 amendment 13).
type SemanticStore interface {
	PutSemanticSearch(ctx context.Context, accountID, name string, req api.AgentContextSemanticSearchRequest) (api.AgentContextSemanticSearch, error)
	SemanticSearch(ctx context.Context, accountID, name string) (api.AgentContextSemanticSearch, error)
	DeleteSemanticSearch(ctx context.Context, accountID, name string) error
	NearestChunks(ctx context.Context, accountID string, res api.AgentContextResolution, query string) (store.Semantic, error)
}

var _ SemanticStore = (*store.Store)(nil)

// addSemantic adds what search by meaning finds to a keyword search's hits.
// It never fails the search: without vectors the keyword hits stand.
func (h *Handler) addSemantic(r *http.Request, acct state.Account, s Store, res api.AgentContextResolution, req api.AgentContextSearchRequest,
	docs []agentcontext.Doc, out *api.AgentContextSearchResult, keyword []agentcontext.Hit) []agentcontext.Hit {
	out.Mode = api.AgentContextSearchKeyword
	semantic, ok := s.(SemanticStore)
	if !ok || req.Mode == api.AgentContextSearchKeyword {
		return keyword
	}
	found, err := semantic.NearestChunks(r.Context(), acct.ID, res, req.Query)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) && r.Context().Err() == nil && h.Log != nil {
			h.Log.WarnContext(r.Context(), "agent contexts: search by meaning failed; keywords answered", "err", err)
		}
		return keyword
	}
	out.Indexing = found.Indexing
	if !found.Ran {
		return keyword
	}
	out.Mode = api.AgentContextSearchHybrid
	return agentcontext.MergeHits(keyword, found.Hits, docs, req.Limit)
}

func (h *Handler) semanticTarget(w http.ResponseWriter, r *http.Request) (SemanticStore, string, bool) {
	name, ok := pathName(w, r)
	if !ok {
		return nil, "", false
	}
	s, ok := h.store(w)
	if !ok {
		return nil, "", false
	}
	semantic, ok := s.(SemanticStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Search by meaning is unavailable on this control-plane host")
	}
	return semantic, name, ok
}

func (h *Handler) failSemantic(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_semantic_search_not_found", "No such package, or it has no search by meaning")
	case errors.Is(err, store.ErrEmbeddingIntegration):
		problem(w, http.StatusUnprocessableEntity, "agent_context_embedding_integration_invalid",
			"integration_id must name one of the account's OpenAI or Gemini integrations")
	default:
		return h.fail(w, r, operation, err)
	}
	return true
}

// PutSemanticSearch answers PUT …/{name}/semantic-search.
func (h *Handler) PutSemanticSearch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.AgentContextSemanticSearchRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"integration_id": "...", "model": "..."}`)
		return
	}
	s, name, ok := h.semanticTarget(w, r)
	if !ok {
		return
	}
	out, err := s.PutSemanticSearch(r.Context(), acct.ID, name, req)
	if h.failSemantic(w, r, "set agent context semantic search", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetSemanticSearch answers GET …/{name}/semantic-search.
func (h *Handler) GetSemanticSearch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.semanticTarget(w, r)
	if !ok {
		return
	}
	out, err := s.SemanticSearch(r.Context(), acct.ID, name)
	if h.failSemantic(w, r, "get agent context semantic search", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteSemanticSearch answers DELETE …/{name}/semantic-search.
func (h *Handler) DeleteSemanticSearch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, name, ok := h.semanticTarget(w, r)
	if !ok {
		return
	}
	if h.failSemantic(w, r, "delete agent context semantic search", s.DeleteSemanticSearch(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

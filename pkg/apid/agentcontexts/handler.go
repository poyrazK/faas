// Package agentcontexts serves /v1/agent-context-packages and
// /v1/agent-context-resolutions (ADR-20261218233807 §1–§2): pushing package
// versions as tar archives, version pointers, diffs, resolutions, and the
// pull API agents read (index, files, search).
package agentcontexts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Store is what the handler needs; *agentcontexts.Store implements it.
type Store interface {
	Push(ctx context.Context, accountID string, plan api.Plan, b agentcontext.Bundle, note string, live bool) (api.AgentContextPushResult, error)
	List(ctx context.Context, accountID string) ([]api.AgentContextPackage, error)
	Get(ctx context.Context, accountID, name string) (api.AgentContextPackage, error)
	Versions(ctx context.Context, accountID, name string) ([]api.AgentContextVersion, error)
	Version(ctx context.Context, accountID, name string, version int) (api.AgentContextVersion, error)
	SetLive(ctx context.Context, accountID, name string, version int) (api.AgentContextPackage, error)
	Rollback(ctx context.Context, accountID, name string) (api.AgentContextPackage, error)
	Delete(ctx context.Context, accountID, name string) error
	Diff(ctx context.Context, accountID, name string, from, to int) (api.AgentContextDiff, error)
	Resolve(ctx context.Context, accountID, name string, version int) (api.AgentContextResolution, error)
	Resolution(ctx context.Context, accountID, resolutionID string) (api.AgentContextResolution, error)
	ReadFile(ctx context.Context, accountID string, res api.AgentContextResolution, path string) (api.AgentContextResolvedFile, []byte, error)
	Docs(ctx context.Context, accountID string, res api.AgentContextResolution) ([]agentcontext.Doc, bool, error)
}

var _ Store = (*store.Store)(nil)

// Handler serves the agent context routes. A nil Store answers 503.
type Handler struct {
	Store Store
	Log   *slog.Logger
	// ModelPrice prices a model for the estimate of a request for fixes; nil
	// estimates tokens only.
	ModelPrice store.ModelPrice
	// LoadApp finds an account's app by slug, answering 404 itself; the
	// binding routes need it.
	LoadApp func(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool)
	// SuiteCheckpoint checks that ref names a ready sandbox checkpoint the
	// caller may start sessions from (§7.3); nil where suites cannot run.
	SuiteCheckpoint func(r *http.Request, acct state.Account, ref string) *api.Problem
	// SuiteAgent checks that name is a hosted agent a suite may run, with
	// drives on a prompt and an agent context; nil until suites run hosted
	// agents.
	SuiteAgent func(r *http.Request, acct state.Account, name string, drives bool) *api.Problem
	// Publisher opens pull requests; nil, or a nil result, where githubd
	// cannot.
	Publisher func() *GitPublisher
	pulls     pullSlots
}

func problem(w http.ResponseWriter, status int, code, detail string) {
	api.WriteProblem(w, api.NewProblem(status, code, http.StatusText(status), detail))
}

// fail maps store and archive errors to problems and reports whether it
// wrote one.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	if err == nil {
		return false
	}
	var p *agentcontext.Problem
	switch {
	case errors.As(err, &p):
		status := http.StatusBadRequest
		switch p.Code {
		case "agent_context_too_large":
			status = http.StatusRequestEntityTooLarge
		case "agent_context_secret_found":
			status = http.StatusUnprocessableEntity
		case "agent_context_path_conflict", "agent_context_version_conflict", "agent_context_cycle", "agent_context_too_deep",
			"agent_context_too_many_packages", "agent_context_dependency_not_found":
			status = http.StatusConflict
		}
		problem(w, status, p.Code, p.Message)
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_not_found", "No such agent context package, version, resolution or file")
	case errors.Is(err, store.ErrPackagesLimit):
		problem(w, http.StatusForbidden, "agent_context_quota_exceeded", "The plan's agent context package limit is reached; delete a package or upgrade the plan")
	case errors.Is(err, store.ErrStorageLimit):
		problem(w, http.StatusForbidden, "agent_context_quota_exceeded", "The plan's stored bytes for agent context packages would be exceeded; delete versions or packages, or upgrade the plan")
	case errors.Is(err, store.ErrNoPreviousLive):
		problem(w, http.StatusConflict, "agent_context_no_previous_version", "The package has no previous live version to roll back to")
	case errors.Is(err, store.ErrFileGone):
		problem(w, http.StatusGone, "agent_context_file_gone", "The file's version was pruned; resolve the package again")
	default:
		httpkit.WriteCustomerInternalProblem(w, r, h.log(), operation, "The agent context request failed", "Retry shortly.", err)
	}
	return true
}

func (h *Handler) log() *slog.Logger {
	if h.Log == nil {
		return slog.Default()
	}
	return h.Log
}

func (h *Handler) store(w http.ResponseWriter) (Store, bool) {
	if h == nil || h.Store == nil {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Agent contexts are unavailable on this control-plane host")
		return nil, false
	}
	return h.Store, true
}

func pathName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if !agentcontext.ValidName(name) {
		problem(w, http.StatusBadRequest, api.CodeValidation, "The package name must be a DNS label")
		return "", false
	}
	return name, true
}

// parseVersion reads a version: a positive integer, or "live" (0).
func parseVersion(s string) (int, bool) {
	if s == "live" {
		return 0, true
	}
	v, err := strconv.Atoi(s)
	return v, err == nil && v >= 1
}

func pathVersion(w http.ResponseWriter, r *http.Request) (int, bool) {
	v, ok := parseVersion(r.PathValue("version"))
	if !ok {
		problem(w, http.StatusBadRequest, api.CodeValidation, "The version must be a positive integer or live")
	}
	return v, ok
}

// List answers GET /v1/agent-context-packages.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, ok := h.store(w)
	if !ok {
		return
	}
	pkgs, err := s.List(r.Context(), acct.ID)
	if h.fail(w, r, "list agent contexts", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextList{Packages: pkgs})
}

// Get answers GET /v1/agent-context-packages/{name}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	pkg, err := s.Get(r.Context(), acct.ID, name)
	if h.fail(w, r, "get agent context", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, pkg)
}

// Delete answers DELETE /v1/agent-context-packages/{name}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	if h.fail(w, r, "delete agent context", s.Delete(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Push answers POST /v1/agent-context-packages/{name}/versions. The body is a tar
// archive, gzip-compressed or not; ?live=true makes the version live and
// ?note= records a note. 201 for a new version, 200 for an identical push.
func (h *Handler) Push(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	note := q.Get("note")
	if len(note) > api.AgentContextNoteMaxLen {
		problem(w, http.StatusBadRequest, api.CodeValidation, fmt.Sprintf("The note must be at most %d bytes", api.AgentContextNoteMaxLen))
		return
	}
	live := false
	if v := q.Get("live"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			problem(w, http.StatusBadRequest, api.CodeValidation, "live must be true or false")
			return
		}
		live = b
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	body := http.MaxBytesReader(w, r.Body, api.AgentContextArchiveMaxBytes+1)
	b, err := agentcontext.ReadArchive(name, body)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		problem(w, http.StatusRequestEntityTooLarge, "agent_context_too_large", fmt.Sprintf("The archive exceeds %d bytes", api.AgentContextArchiveMaxBytes))
		return
	}
	if h.fail(w, r, "read agent context archive", err) {
		return
	}
	_, _ = io.Copy(io.Discard, body)
	res, err := s.Push(r.Context(), acct.ID, acct.Plan, b, note, live)
	if h.fail(w, r, "push agent context", err) {
		return
	}
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	httpkit.WriteJSON(w, status, res)
}

// Versions answers GET /v1/agent-context-packages/{name}/versions.
func (h *Handler) Versions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	vs, err := s.Versions(r.Context(), acct.ID, name)
	if h.fail(w, r, "list agent context versions", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextVersionList{Versions: vs})
}

// Version answers GET /v1/agent-context-packages/{name}/versions/{version}.
func (h *Handler) Version(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	version, ok := pathVersion(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	v, err := s.Version(r.Context(), acct.ID, name, version)
	if h.fail(w, r, "get agent context version", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, v)
}

// SetLive answers PUT /v1/agent-context-packages/{name}/live.
func (h *Handler) SetLive(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	var req api.AgentContextLiveRequest
	if err := httpkit.DecodeJSONSized(r, &req, 1<<10); err != nil || req.Version < 1 {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"version": N} with N ≥ 1`)
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	pkg, err := s.SetLive(r.Context(), acct.ID, name, req.Version)
	if h.fail(w, r, "set agent context live version", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, pkg)
}

// Rollback answers POST /v1/agent-context-packages/{name}/rollback.
func (h *Handler) Rollback(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	pkg, err := s.Rollback(r.Context(), acct.ID, name)
	if h.fail(w, r, "roll back agent context", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, pkg)
}

// Diff answers GET /v1/agent-context-packages/{name}/diff?from=N&to=M (to defaults
// to live).
func (h *Handler) Diff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	to := q.Get("to")
	if to == "" {
		to = "live"
	}
	from, ok1 := parseVersion(q.Get("from"))
	toV, ok2 := parseVersion(to)
	if !ok1 || !ok2 {
		problem(w, http.StatusBadRequest, api.CodeValidation, "from and to must be positive integers or live")
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	d, err := s.Diff(r.Context(), acct.ID, name, from, toV)
	if h.fail(w, r, "diff agent context versions", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, d)
}

// resolution finds the resolution a pull route names: a recorded one by
// {id}, or a fresh resolution of {name}/versions/{version}.
func (h *Handler) resolution(w http.ResponseWriter, r *http.Request, acct state.Account) (Store, api.AgentContextResolution, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, api.AgentContextResolution{}, false
	}
	if rid := r.PathValue("id"); rid != "" {
		res, err := s.Resolution(r.Context(), acct.ID, rid)
		return s, res, !h.fail(w, r, "get agent context resolution", err)
	}
	name, ok := pathName(w, r)
	if !ok {
		return nil, api.AgentContextResolution{}, false
	}
	version, ok := pathVersion(w, r)
	if !ok {
		return nil, api.AgentContextResolution{}, false
	}
	var res api.AgentContextResolution
	var err error
	key := strings.TrimSpace(r.Header.Get(api.AgentContextRunHeader))
	if canaries, ok := s.(CanaryResolver); ok && version == 0 && agentcontext.ValidRunKey(key) {
		// §7.2: a run the package's canary assigns to its candidate reads
		// the candidate in place of live.
		res, err = canaries.ResolveForRun(r.Context(), acct.ID, name, version, key)
	} else {
		res, err = s.Resolve(r.Context(), acct.ID, name, version)
	}
	return s, res, !h.fail(w, r, "resolve agent context", err)
}

// Resolve answers POST /v1/agent-context-packages/{name}/versions/{version}/resolve
// and GET /v1/agent-context-resolutions/{id}.
func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, res, ok := h.resolution(w, r, acct); ok {
		httpkit.WriteJSON(w, http.StatusOK, res)
	}
}

// Index answers GET …/index: the resolution and its INDEX.md.
func (h *Handler) Index(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runKey, ok := readRunKey(w, r)
	if !ok {
		return
	}
	_, res, ok := h.resolution(w, r, acct)
	if !ok {
		return
	}
	h.recordRead(r, acct, runKey, store.ReadEvent{Kind: api.AgentContextEventIndex, Resolution: res,
		Package: res.Root.Name, Version: res.Root.Version})
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextIndex{Resolution: res, Markdown: RenderIndex(res)})
}

// RenderIndex renders INDEX.md for an API resolution.
func RenderIndex(res api.AgentContextResolution) string {
	return agentcontext.RenderIndex(agentcontext.Resolution{Root: res.Root, Packages: res.Packages, Files: res.Files, Digest: res.Digest})
}

// File answers GET …/files/{path...} with the file's bytes as UTF-8 text.
func (h *Handler) File(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runKey, ok := readRunKey(w, r)
	if !ok {
		return
	}
	s, res, ok := h.resolution(w, r, acct)
	if !ok {
		return
	}
	f, body, err := s.ReadFile(r.Context(), acct.ID, res, r.PathValue("path"))
	if h.fail(w, r, "read agent context file", err) {
		return
	}
	h.recordRead(r, acct, runKey, store.ReadEvent{Kind: api.AgentContextEventRead, Resolution: res,
		Package: f.Package, Version: f.Version, Path: f.Path})
	hdr := w.Header()
	hdr.Set("Content-Type", contentType(f.Path))
	hdr.Set("ETag", `"`+f.SHA256+`"`)
	hdr.Set(api.AgentContextHeader, fmt.Sprintf("%s@%d;res=%s", f.Package, f.Version, res.ID))
	hdr.Set("X-Content-Type-Options", "nosniff")
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, f.SHA256) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func contentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".md"), strings.HasSuffix(p, ".markdown"):
		return "text/markdown; charset=utf-8"
	case strings.HasSuffix(p, ".json"):
		return "application/json"
	default:
		return "text/plain; charset=utf-8"
	}
}

// Search answers POST …/search.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request, acct state.Account) {
	runKey, ok := readRunKey(w, r)
	if !ok {
		return
	}
	var req api.AgentContextSearchRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"query": "...", "limit"?: N, "mode"?: "keyword"}`)
		return
	}
	if req.Mode != "" && req.Mode != api.AgentContextSearchKeyword && req.Mode != api.AgentContextSearchHybrid {
		problem(w, http.StatusBadRequest, api.CodeValidation, "mode must be keyword or hybrid")
		return
	}
	s, res, ok := h.resolution(w, r, acct)
	if !ok {
		return
	}
	h.recordRead(r, acct, runKey, store.ReadEvent{Kind: api.AgentContextEventSearch, Resolution: res,
		Package: res.Root.Name, Version: res.Root.Version, Path: truncateQuery(req.Query)})
	docs, truncated, err := s.Docs(r.Context(), acct.ID, res)
	if h.fail(w, r, "load agent context files", err) {
		return
	}
	hits, err := agentcontext.Search(req.Query, docs, req.Limit)
	if h.fail(w, r, "search agent context", err) {
		return
	}
	out := api.AgentContextSearchResult{ResolutionID: res.ID, Truncated: truncated}
	hits = h.addSemantic(r, acct, s, res, req, docs, &out, hits)
	out.Hits = make([]api.AgentContextSearchHit, len(hits))
	for i, hit := range hits {
		out.Hits[i] = api.AgentContextSearchHit{Path: hit.Path, Line: hit.Line, Text: hit.Text, MatchedTerms: hit.Matched,
			EndLine: hit.EndLine, Similarity: hit.Similarity}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// truncateQuery keeps a search event's query short; the event stores it in
// its path column.
func truncateQuery(q string) string {
	if len(q) > 200 {
		return q[:200]
	}
	return q
}

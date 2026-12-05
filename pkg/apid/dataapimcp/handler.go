// Package dataapimcp serves MCP data tools for a Data API (ADR-20261129150000).
// apid holds one server key per app (slot m), sealed, and sends an agent's
// reads and writes to the app's platform URL with it, so the Data API's
// row-level security decides what the agent may see and change. Writes reach
// this package only after the agent approval gate classified their route.
package dataapimcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	keystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// KeyStore keeps the sealed keys.
type KeyStore interface {
	Put(ctx context.Context, accountID, appID string, key keystore.Key) error
	Get(ctx context.Context, accountID, appID string) (keystore.Key, error)
	Delete(ctx context.Context, accountID, appID string) error
}

// Handler serves the settings and request routes. Seal and Open bind a key
// to its app with the namespace Namespace(appID).
type Handler struct {
	Store  KeyStore
	Seal   func(namespace string, key []byte) ([]byte, error)
	Open   func(ctx context.Context, sealed []byte) (namespace string, key []byte, err error)
	Client *http.Client
	// AppURL is the app's platform HTTPS origin, never a custom domain.
	AppURL func(slug string) string
	Log    *slog.Logger
	Audit  func(ctx context.Context, kind, accountID string, data map[string]any)
}

// Namespace is the seal namespace of an app's key.
func Namespace(appID string) string { return "data_api_mcp:" + appID }

func (h Handler) available(w http.ResponseWriter) bool {
	if h.Store == nil || h.Seal == nil || h.Open == nil {
		api.WriteProblem(w, api.ErrCapacity("MCP data tools are not available on this platform"))
		return false
	}
	return true
}

// Settings answers whether the app's MCP data tools are on.
func (h Handler) Settings(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	out := api.DataAPIMCPSettingsResponse{App: app.Slug}
	key, err := h.Store.Get(r.Context(), acct.ID, app.ID)
	switch {
	case errors.Is(err, keystore.ErrNotFound):
	case err != nil:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp settings", "Could not read the MCP data tool settings.", "Retry shortly.", err)
		return
	default:
		updated := key.UpdatedAt.UTC()
		out.Enabled, out.Subject, out.ReadOnly, out.UpdatedAt = true, key.Subject, key.ReadOnly, &updated
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Enable seals and stores the key the CLI made for slot m.
func (h Handler) Enable(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	var req api.DataAPIMCPSettingsRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPEnvelopeBytes) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	sealed, err := h.Seal(Namespace(app.ID), []byte(req.Key))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not seal the MCP data tool key"))
		return
	}
	if err := h.Store.Put(r.Context(), acct.ID, app.ID, keystore.Key{Sealed: sealed, Subject: req.Subject, ReadOnly: req.ReadOnly}); err != nil {
		if errors.Is(err, keystore.ErrNotFound) {
			httpkit.NotFound(w, "app")
			return
		}
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp enable", "Could not store the MCP data tool key.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_enabled", acct.ID, map[string]any{"app": app.Slug, "read_only": req.ReadOnly, "subject_set": req.Subject != ""})
	now := time.Now().UTC()
	httpkit.WriteJSON(w, http.StatusOK, api.DataAPIMCPSettingsResponse{App: app.Slug, Enabled: true, Subject: req.Subject, ReadOnly: req.ReadOnly, UpdatedAt: &now})
}

// Disable forgets the key.
func (h Handler) Disable(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	if err := h.Store.Delete(r.Context(), acct.ID, app.ID); err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp disable", "Could not remove the MCP data tool key.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_disabled", acct.ID, map[string]any{"app": app.Slug})
	w.WriteHeader(http.StatusNoContent)
}

// Request sends one operation of route (read, write or delete) to the app.
func (h Handler) Request(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, route string) {
	if !h.available(w) {
		return
	}
	var req api.DataAPIMCPRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPBodyMaxBytes+api.DataAPIMCPQueryMaxBytes+api.DataAPIMCPEnvelopeBytes) {
		return
	}
	query, err := req.Validate(route)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if req.Operation == api.DataAPIMCPSelect && !boundRows(w, query) {
		return
	}
	key, ok := h.key(w, r, acct, app)
	if !ok {
		return
	}
	if key.readOnly && route != "read" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPReadOnly, "MCP data tools are read-only",
			"the owner turned on MCP data tools for "+app.Slug+" with --mcp-read-only").
			WithHint("Ask the owner to run gregale data-api configure "+app.Slug+" --mcp on without --mcp-read-only."))
		return
	}
	target := h.AppURL(app.Slug) + req.Path()
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	out, prob := h.send(r.Context(), req, target, key)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out.App = app.Slug
	switch {
	case req.Operation == api.DataAPIMCPSignFile:
		// A signed link is a bearer share of the file for up to 7 days, so
		// it is audited although it travels the read route
		// (ADR-20261021101510 amendment 4).
		data := map[string]any{"app": app.Slug, "operation": req.Operation, "bucket": req.Bucket, "file": req.File, "status": out.Status}
		if len(req.Body) > 0 {
			data["options"] = req.Body
		}
		h.audit(r.Context(), "data_api.mcp_sign_file", acct.ID, data)
	case route != "read":
		h.audit(r.Context(), "data_api.mcp_"+route, acct.ID, map[string]any{"app": app.Slug, "operation": req.Operation, "relation": req.Relation, "function": req.Function, "status": out.Status})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// boundRows adds the default limit to a select, and refuses one above the cap.
func boundRows(w http.ResponseWriter, query map[string][]string) bool {
	values := query["limit"]
	if len(values) == 0 {
		query["limit"] = []string{strconv.Itoa(api.DataAPIMCPDefaultRows)}
		return true
	}
	n, err := strconv.Atoi(values[0])
	if len(values) != 1 || err != nil || n < 1 || n > api.DataAPIMCPMaxRows {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("limit must be one number from 1 to %d", api.DataAPIMCPMaxRows)))
		return false
	}
	return true
}

type openedKey struct {
	key      string
	subject  string
	readOnly bool
}

func (h Handler) key(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) (openedKey, bool) {
	stored, err := h.Store.Get(r.Context(), acct.ID, app.ID)
	if errors.Is(err, keystore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeDataAPIMCPDisabled, "MCP data tools are off for this Data API",
			"the owner has not turned on MCP data tools for "+app.Slug).
			WithHint("Ask the owner to run gregale data-api configure "+app.Slug+" --mcp on."))
		return openedKey{}, false
	}
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp key", "Could not read the MCP data tool key.", "Retry shortly.", err)
		return openedKey{}, false
	}
	namespace, plain, err := h.Open(r.Context(), stored.Sealed)
	if err != nil || namespace != Namespace(app.ID) {
		httpkit.LogCustomerFailure(h.Log, "data api mcp key open", fmt.Errorf("app %s: namespace %q: %w", app.ID, namespace, err))
		api.WriteProblem(w, api.ErrCapacity("could not open the MCP data tool key; run gregale data-api configure "+app.Slug+" --mcp on again"))
		return openedKey{}, false
	}
	return openedKey{key: string(plain), subject: stored.Subject, readOnly: stored.ReadOnly}, true
}

// noRedirectClient is the client send uses when the handler has none: one
// shared client keeps the transport's connection pool, and a redirect is
// returned to the caller rather than followed with the API key.
var noRedirectClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (h Handler) send(ctx context.Context, req api.DataAPIMCPRequest, target string, key openedKey) (api.DataAPIMCPResponse, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, api.DataAPIMCPTimeout)
	defer cancel()
	var body io.Reader
	if len(req.Body) > 0 {
		body = bytes.NewReader(req.Body)
	}
	outbound, err := http.NewRequestWithContext(ctx, req.HTTPMethod(), target, body)
	if err != nil {
		return api.DataAPIMCPResponse{}, api.ErrValidation("could not build the Data API request")
	}
	outbound.Header.Set("Authorization", "Bearer "+key.key)
	outbound.Header.Set("Accept", "application/json")
	outbound.Header.Set("Cache-Control", "no-cache")
	if key.subject != "" {
		outbound.Header.Set("X-Gregale-Subject", key.subject)
	}
	if req.Schema != "" {
		outbound.Header.Set("Accept-Profile", req.Schema)
		outbound.Header.Set("Content-Profile", req.Schema)
	}
	if body != nil {
		outbound.Header.Set("Content-Type", "application/json")
	}
	switch {
	case req.Upsert:
		outbound.Header.Set("Prefer", "return=representation,resolution=merge-duplicates")
	case req.Operation == api.DataAPIMCPInsert || req.Operation == api.DataAPIMCPUpdate || req.Operation == api.DataAPIMCPDelete:
		outbound.Header.Set("Prefer", "return=representation")
	}
	client := h.Client
	if client == nil {
		client = noRedirectClient
	}
	started := time.Now()
	response, err := client.Do(outbound)
	if err != nil {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusBadGateway, api.CodeDataAPIMCPUnreachable, "Data API unreachable", "the Data API did not answer in time").
			WithHint("Check gregale data-api status, then retry.")
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, api.DataAPIMCPResponseMaxBytes+1))
	if err != nil {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusBadGateway, api.CodeDataAPIMCPUnreachable, "Data API unreachable", "the Data API's answer was cut short")
	}
	if len(raw) > api.DataAPIMCPResponseMaxBytes {
		return api.DataAPIMCPResponse{}, api.NewProblem(http.StatusUnprocessableEntity, api.CodeDataAPIMCPResponseLarge, "Answer too large",
			"the Data API answered with more than 1 MiB").WithHint("Ask for fewer columns with select= or fewer rows with limit=.")
	}
	out := api.DataAPIMCPResponse{Status: response.StatusCode, ContentRange: response.Header.Get("Content-Range"), DurationMS: time.Since(started).Milliseconds()}
	switch {
	case len(bytes.TrimSpace(raw)) == 0:
	case json.Valid(raw):
		out.Body = raw
	default:
		out.Body, _ = json.Marshal(string(raw))
	}
	return out, nil
}

func (h Handler) audit(ctx context.Context, kind, accountID string, data map[string]any) {
	if h.Audit != nil {
		h.Audit(ctx, kind, accountID, data)
	}
}

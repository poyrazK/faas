// Package issuebrowser takes the errors a customer's pages report with a
// public browser key (ADR-20261230093736).
//
// adr: 20261230093736
package issuebrowser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

// Capability releases browser errors to an account.
const Capability = "issue-browser-errors"

// Store is what ingestion reads and writes.
type Store interface {
	FindIssueBrowserKey(ctx context.Context, key string) (api.IssueBrowserKey, string, error)
	TouchIssueBrowserKey(ctx context.Context, id string, now time.Time) error
	RecordIssue(ctx context.Context, in state.RecordIssueParams) (api.IssueEventResponse, error)
	MapReader
}

// Deployments finds the release an event belongs to.
type Deployments interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
	LiveDeployments(ctx context.Context, appID string) ([]state.Deployment, error)
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
}

// Ingest answers POST /v1/issue-events/browser. The zero limiter works.
type Ingest struct {
	Store       Store
	Deployments Deployments
	// Owner returns the account that pays for the app.
	Owner    func(context.Context, state.App) (state.Account, error)
	Released func(state.Account, state.App) bool
	Observe  func(api.IssueEventResponse, error)
	Limiter  *Limiter
	Maps     *Maps
	Log      *slog.Logger
}

// NewKey returns a new browser key.
func NewKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return api.IssueBrowserKeyPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// Limiter bounds each key's batches in memory, per apid.
type Limiter struct {
	mu   sync.Mutex
	keys map[string]*rate.Limiter
}

func (l *Limiter) allow(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil || len(l.keys) > 10_000 {
		l.keys = map[string]*rate.Limiter{}
	}
	if l.keys[id] == nil {
		l.keys[id] = rate.NewLimiter(api.IssueBrowserKeyRequestsPerSecond, api.IssueBrowserKeyBurst)
	}
	return l.keys[id].Allow()
}

// KnownKey reports whether the request carries an active browser key.
func KnownKey(r *http.Request, store Store) bool {
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(raw, api.IssueBrowserKeyPrefix) {
		return false
	}
	_, _, err := store.FindIssueBrowserKey(r.Context(), raw)
	return err == nil
}

func (h *Ingest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, credential, acct, ok := h.authorize(w, r)
	if !ok {
		return
	}
	var req api.IngestIssueBrowserEventsRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.IssueEventMaxBytes) {
		return
	}
	if n := len(req.Events); n == 0 || n > api.IssueBrowserBatchMax {
		api.WriteProblem(w, api.ErrValidation("a batch carries 1 to 10 events").WithLimit(api.IssueBrowserBatchMax, int64(n)))
		return
	}
	now := time.Now().UTC()
	live, err := h.liveDeployment(r.Context(), credential.AppID, credential.Environment)
	if err != nil {
		h.unavailable(w, r, "live deployment", err)
		return
	}
	var out api.IssueBrowserEventsResponse
	for _, event := range req.Events {
		target := credential
		if target.DeploymentID, err = h.deployment(r.Context(), event.DeploymentID, credential.AppID, live); err != nil {
			h.unavailable(w, r, "deployment", err)
			return
		}
		if target.DeploymentID == "" && event.DeploymentID == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "issue_browser_no_deployment", "No live deployment",
				"the key's app has no live deployment in this environment to file the error under"))
			return
		}
		if err := h.record(r, target, acct, event, now, &out); err != nil {
			h.unavailable(w, r, "record", err)
			return
		}
	}
	if err := h.Store.TouchIssueBrowserKey(r.Context(), key.ID, now); err != nil {
		h.Log.WarnContext(r.Context(), "browser issue key last use", "err", err, "key", key.ID)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// record stores one event and counts what happened to it. Only a failure
// that a retry can fix is returned; a retry is safe because event IDs are
// recorded once.
func (h *Ingest) record(r *http.Request, target state.IssueCredential, acct state.Account, in api.IssueBrowserEvent, now time.Time, out *api.IssueBrowserEventsResponse) error {
	limits := acct.Plan.IssueLimits()
	var maps issues.BrowserMapLoader
	if target.DeploymentID != "" {
		maps = h.Maps.Loader(r.Context(), h.Store, target.AppID, target.DeploymentID, h.Log)
	}
	event, fingerprint, title, err := issues.NormalizeBrowser(in, r.UserAgent(), now, limits, maps)
	if errors.Is(err, issues.ErrBrowserMapsUnavailable) {
		return err
	}
	if errors.Is(err, issues.ErrBrowserFiltered) {
		out.Dropped.Filtered++
		return nil
	}
	if err != nil || target.DeploymentID == "" {
		out.Dropped.Invalid++
		return nil //nolint:nilerr // a bad event is counted; the rest of the batch is kept
	}
	result, err := h.Store.RecordIssue(r.Context(), state.RecordIssueParams{Credential: target, Event: event, Fingerprint: fingerprint, Title: title,
		PayloadHash: payloadDigest(in), GroupingVersion: issues.GroupingVersionFor(event), Limits: limits, Now: now, EnforceResourcePolicy: true})
	h.Observe(result, err)
	switch {
	case err == nil:
		out.Accepted++
	case errors.Is(err, state.ErrIssueQuota), errors.Is(err, state.ErrIssueRateLimited):
		out.Dropped.Limit++
	case errors.Is(err, state.ErrIssueEventConflict), errors.Is(err, state.ErrInvalidArgument), errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrIssuePolicyChanged):
		out.Dropped.Invalid++
	default:
		return err
	}
	return nil
}

func payloadDigest(in api.IssueBrowserEvent) string {
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// deployment returns the deployment the page names when it is the app's, the
// live one when it names none, and "" when the event cannot be filed.
func (h *Ingest) deployment(ctx context.Context, named, appID, live string) (string, error) {
	if named == "" {
		return live, nil
	}
	if _, err := uuid.Parse(named); err != nil {
		return "", nil //nolint:nilerr // not an ID: the event cannot be filed
	}
	d, err := h.Deployments.DeploymentByID(ctx, named)
	if errors.Is(err, state.ErrNotFound) || err == nil && d.AppID != appID {
		return "", nil
	}
	return d.ID, err
}

// liveDeployment is the release serving an environment, or "" without one.
// "application" is production; a candidate without traffic never stands for
// it, because no visitor has seen its pages.
func (h *Ingest) liveDeployment(ctx context.Context, appID, environment string) (string, error) {
	var d state.Deployment
	var err error
	if environment == "application" {
		d, err = state.ResolveProductionDeployment(ctx, h.Deployments, appID)
	} else {
		d, err = h.Deployments.LiveDeploymentForScope(ctx, appID, environment)
	}
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	return d.ID, err
}

func (h *Ingest) authorize(w http.ResponseWriter, r *http.Request) (api.IssueBrowserKey, state.IssueCredential, state.Account, bool) {
	refuse := func(p *api.Problem) (api.IssueBrowserKey, state.IssueCredential, state.Account, bool) {
		api.WriteProblem(w, p)
		return api.IssueBrowserKey{}, state.IssueCredential{}, state.Account{}, false
	}
	failed := func(what string, err error) (api.IssueBrowserKey, state.IssueCredential, state.Account, bool) {
		h.unavailable(w, r, what, err)
		return api.IssueBrowserKey{}, state.IssueCredential{}, state.Account{}, false
	}
	unauthorized := api.NewProblem(http.StatusUnauthorized, "issue_ingest_unauthorized", "Unauthorized", "send an active browser key as Authorization: Bearer gib_...")
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(raw, api.IssueBrowserKeyPrefix) {
		return refuse(unauthorized)
	}
	key, appID, err := h.Store.FindIssueBrowserKey(r.Context(), raw)
	if errors.Is(err, state.ErrNotFound) {
		return refuse(unauthorized)
	}
	if err != nil {
		return failed("key", err)
	}
	if !allowOrigin(w, r.Header.Get("Origin"), key.AllowedOrigins) {
		return refuse(api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Origin not allowed",
			"this browser key accepts errors only from its allowed origins"))
	}
	if !h.Limiter.allow(key.ID) {
		w.Header().Set("Retry-After", "1")
		return refuse(api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many error batches", "this browser key is sending too often"))
	}
	app, err := h.Deployments.AppByID(r.Context(), appID)
	if errors.Is(err, state.ErrNotFound) {
		return refuse(unauthorized)
	}
	if err != nil {
		return failed("app", err)
	}
	acct, err := h.Owner(r.Context(), app)
	if err != nil {
		return failed("account", err)
	}
	// One answer for every reason, because anyone can read it.
	if !acct.Active() || !acct.Plan.IssueLimits().Enabled || !h.Released(acct, app) {
		return refuse(api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Browser errors unavailable", "browser errors are not available for this app"))
	}
	return key, state.IssueCredential{AccountID: app.AccountID, AppID: app.ID, Environment: key.Environment}, acct, true
}

func allowOrigin(w http.ResponseWriter, origin string, allowed []string) bool {
	for _, a := range allowed {
		if strings.EqualFold(origin, a) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			return true
		}
	}
	return false
}

// unavailable answers a failed read or write with a retryable 503, never a
// 401: a 401 counts toward the caller's address limit.
func (h *Ingest) unavailable(w http.ResponseWriter, r *http.Request, what string, err error) {
	if !errors.Is(err, context.Canceled) {
		h.Log.WarnContext(r.Context(), "browser issue ingest: "+what, "err", err)
	}
	w.Header().Set("Retry-After", "5")
	api.WriteProblem(w, api.ErrCapacity("could not record the errors; retry the batch"))
}

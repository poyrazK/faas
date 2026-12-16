// adr: 20261205155648 — amendment 6: a configuration, scaling or routing
// request a developer or plain key makes in a protected production
// environment waits as a held change. Only its fingerprint and the names it
// touches are kept, never its body; once an owner or admin approves it, the
// same requester repeating the same request applies it, once.
package apidserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldRequestSummary is what the approver sees of a held request: the route
// and the names it touches, never a value.
type heldRequestSummary struct {
	App    string   `json:"app,omitempty"`
	Method string   `json:"method"`
	Route  string   `json:"route"`
	Path   string   `json:"path"`
	Keys   []string `json:"keys,omitempty"`
	Fields []string `json:"fields,omitempty"`
}

// heldRequestProblem decides a request that waits for approval: nil when an
// approved, unused change for the same request by the same requester lets it
// through now (it is marked used), else the held change's 428. A request
// that cannot be held (no requester, a body over the JSON limit, no change
// store) is refused to the caller.
func (s *server) heldRequestProblem(r *http.Request, app state.App, env state.ProjectEnvironment, change protectedChange) *api.Problem {
	ctx := r.Context()
	store, ok := s.environmentChanges()
	requester := schedulerAccountID(r, state.Account{})
	body, readOK := readRestoredBody(r)
	if !ok || requester == "" || !readOK {
		return api.ErrProtectedChangeNeedsApprover(env.Slug, change.what())
	}
	fingerprint := requestFingerprint(r, body)
	latest, err := store.LatestRequestChange(ctx, env.ID, requester, fingerprint)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "read held request", err)
		return api.ErrInternal("Gregale could not read this request's approval.").WithHint("Retry in a moment.")
	}
	if err == nil {
		if p, done := s.useOrShowHeldRequest(r, app, env, latest); done {
			return p
		}
	}
	policy, p := s.heldChangePolicy(ctx, env)
	if p != nil {
		return p
	}
	owner := actorAccount(r, state.Account{})
	summary, _ := json.Marshal(heldRequestSummary{
		App: app.Slug, Method: r.Method, Route: protectedChangePattern(r.Pattern), Path: r.URL.Path,
		Keys: requestKeys(r, body), Fields: bodyFields(body),
	})
	held, err := store.HoldRequest(ctx, state.EnvironmentChange{
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID, AppID: app.ID,
		Kind: state.EnvironmentChangeKind(change), RequestFingerprint: fingerprint, Summary: summary,
		RequestedByAccountID: requester, RequestedByPrincipal: releaseApprovalActorLabel(r, owner),
		ExpiresAt: time.Now().UTC().Add(policy.TTLOrDefault()),
	})
	if err != nil {
		logCustomerFailure(s.log, "record held request", err)
		return api.ErrInternal("Gregale could not record this request for approval.").WithHint("Retry in a moment.")
	}
	result := state.DeploymentHoldResult{Created: held}
	s.auditDeploymentHeld(r, state.Account{ID: app.AccountID}, app, result)
	return s.heldRequestAnswer(r, app, held)
}

// useOrShowHeldRequest handles a request whose latest held change exists:
// an approved, unused one within the expiry window from its approval lets it
// through once; a pending one is shown again instead of asking twice. done
// is false when a new change should be asked for.
func (s *server) useOrShowHeldRequest(r *http.Request, app state.App, env state.ProjectEnvironment, c state.EnvironmentChange) (*api.Problem, bool) {
	ctx := r.Context()
	now := time.Now()
	switch c.Status(now) {
	case state.EnvironmentChangePending:
		return s.heldRequestAnswer(r, app, c), true
	case state.EnvironmentChangeApproved:
		policy, p := s.heldChangePolicy(ctx, env)
		if p != nil {
			return p, true
		}
		if c.AppliedAt != nil || c.DecidedAt == nil || now.Sub(*c.DecidedAt) >= policy.TTLOrDefault() {
			return nil, false
		}
		store, _ := s.environmentChanges()
		if _, err := store.ConsumeRequestChange(ctx, c.ID, now); err != nil {
			if errors.Is(err, state.ErrEnvironmentChangeNotPending) {
				return nil, false // another repeat used it first
			}
			logCustomerFailure(s.log, "use held request", err)
			return api.ErrInternal("Gregale could not use this request's approval.").WithHint("Retry in a moment."), true
		}
		if s.audit != nil {
			s.audit.Emit(ctx, "environment.change_applied", &c.AccountID, map[string]any{
				"change": c.ID, "environment_id": c.EnvironmentID, "kind": string(c.Kind),
				"actor": configActor(r, actorAccount(r, state.Account{})),
			})
		}
		return nil, true
	}
	return nil, false
}

// heldRequestAnswer is the 428 a held request gets.
func (s *server) heldRequestAnswer(r *http.Request, app state.App, c state.EnvironmentChange) *api.Problem {
	view := s.environmentChangeView(r.Context(), c, app.Slug)
	return api.ErrEnvironmentChangeApprovalRequired(view, s.environmentChangeStatusPath(r, app, view))
}

// environmentChangeStatusPath is where a held change's status is read: the
// organization path when the project belongs to a company organization.
func (s *server) environmentChangeStatusPath(r *http.Request, app state.App, view api.EnvironmentChange) string {
	tail := "/projects/" + url.PathEscape(view.Project) + "/environments/" + url.PathEscape(view.Environment) +
		"/changes/" + url.PathEscape(view.ID)
	if app.OrgID != "" {
		if org, err := s.store.OrgByID(r.Context(), app.OrgID); err == nil && !org.Personal && org.Slug != "" {
			return "/v1/orgs/" + url.PathEscape(org.Slug) + tail
		}
	}
	return "/v1" + tail
}

// readRestoredBody reads a request body up to the JSON limit and restores
// it for the handler. ok is false for a larger body, which cannot be
// fingerprinted.
func readRestoredBody(r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, httpkit.DefaultJSONBodyMaxBytes+1))
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, err == nil && int64(len(body)) <= httpkit.DefaultJSONBodyMaxBytes
}

// requestFingerprint identifies a request: its method, path, query and a
// digest of its body. Repeating the request yields the same fingerprint.
func requestFingerprint(r *http.Request, body []byte) string {
	bodySum := sha256.Sum256(body)
	h := sha256.New()
	for _, part := range []string{r.Method, r.URL.EscapedPath(), r.URL.Query().Encode(), hex.EncodeToString(bodySum[:])} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// requestKeys names the variables, secrets, flags or workloads a request
// touches: its {key}, {workload} or flag {key} path value and, for a batch,
// the names in its body.
func requestKeys(r *http.Request, body []byte) []string {
	var keys []string
	for _, name := range []string{"key", "workload"} {
		if v := strings.TrimSpace(r.PathValue(name)); v != "" {
			keys = append(keys, v)
		}
	}
	var batch struct {
		Values map[string]json.RawMessage `json:"values"`
		Delete []string                   `json:"delete"`
	}
	if json.Unmarshal(body, &batch) == nil {
		for k := range batch.Values {
			keys = append(keys, k)
		}
		keys = append(keys, batch.Delete...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// bodyFields lists a JSON object body's top-level field names, never their
// values.
func bodyFields(body []byte) []string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return nil
	}
	out := make([]string, 0, len(fields))
	for f := range fields {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

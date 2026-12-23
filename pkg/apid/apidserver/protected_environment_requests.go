// adr: 20261205155648 — amendment 6: a configuration, scaling or routing
// request a developer or plain key makes in a protected production
// environment waits as a held change. Only its fingerprint and the names it
// touches are kept, never its body; once an owner or admin approves it, the
// same requester repeating the same request applies it, once.
package apidserver

import (
	"bytes"
	"context"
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

// heldRequestProblem decides a request that waits for approval. An
// approved, unused change for the same request by the same requester lets
// it through now: the problem is nil and the use is claimed, to be kept when
// the handler succeeds and given back when it does not. Otherwise it answers
// the held change's 428. A request that cannot be held (no requester, a
// body over the JSON limit, no change store) is refused to the caller.
func (s *server) heldRequestProblem(r *http.Request, app state.App, env state.ProjectEnvironment, change protectedChange) (*api.Problem, *approvalUse) {
	ctx := r.Context()
	store, ok := s.environmentChanges()
	requester := schedulerAccountID(r, state.Account{})
	body, readOK := readRestoredBody(r)
	if !ok || requester == "" || !readOK {
		return api.ErrProtectedChangeNeedsApprover(env.Slug, change.what()), nil
	}
	fingerprint := requestFingerprint(r, body)
	latest, err := store.LatestRequestChange(ctx, env.ID, requester, fingerprint)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "read held request", err)
		return api.ErrInternal("Gregale could not read this request's approval.").WithHint("Retry in a moment."), nil
	}
	if err == nil {
		if p, use, done := s.useOrShowHeldRequest(r, app, env, latest); done {
			return p, use
		}
	}
	policy, p := s.heldChangePolicy(ctx, env)
	if p != nil {
		return p, nil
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
		return api.ErrInternal("Gregale could not record this request for approval.").WithHint("Retry in a moment."), nil
	}
	result := state.DeploymentHoldResult{Created: held}
	s.auditDeploymentHeld(r, state.Account{ID: app.AccountID}, app, result)
	return s.heldRequestAnswer(r, app, held), nil
}

// useOrShowHeldRequest handles a request whose latest held change exists:
// an approved, unused one within the expiry window from its approval is
// claimed for this request; a pending one is shown again instead of asking
// twice. done is false when a new change should be asked for.
func (s *server) useOrShowHeldRequest(r *http.Request, app state.App, env state.ProjectEnvironment, c state.EnvironmentChange) (*api.Problem, *approvalUse, bool) {
	ctx := r.Context()
	now := time.Now()
	switch c.Status(now) {
	case state.EnvironmentChangePending:
		return s.heldRequestAnswer(r, app, c), nil, true
	case state.EnvironmentChangeApproved:
		policy, p := s.heldChangePolicy(ctx, env)
		if p != nil {
			return p, nil, true
		}
		if c.AppliedAt != nil || c.DecidedAt == nil || now.Sub(*c.DecidedAt) >= policy.TTLOrDefault() {
			return nil, nil, false
		}
		use, err := s.claimApproval(ctx, c, now)
		if errors.Is(err, state.ErrEnvironmentChangeNotPending) {
			return nil, nil, false // another repeat used it first
		}
		if err != nil {
			return api.ErrInternal("Gregale could not use this request's approval.").WithHint("Retry in a moment."), nil, true
		}
		return nil, use, true
	}
	return nil, nil, false
}

// approvalUse is an approved held change claimed for the request in hand.
type approvalUse struct {
	change state.EnvironmentChange
	at     time.Time
}

// claimApproval marks an approved request or rollback used by the request
// in hand. ErrEnvironmentChangeNotPending means another request used it.
func (s *server) claimApproval(ctx context.Context, c state.EnvironmentChange, now time.Time) (*approvalUse, error) {
	store, ok := s.environmentChanges()
	if !ok {
		return nil, state.ErrEnvironmentChangeNotPending
	}
	used, err := store.UseApprovedChange(ctx, c.ID, now)
	if err != nil {
		if !errors.Is(err, state.ErrEnvironmentChangeNotPending) {
			logCustomerFailure(s.log, "use held change approval", err)
		}
		return nil, err
	}
	at := now
	if used.AppliedAt != nil {
		at = *used.AppliedAt
	}
	return &approvalUse{change: used, at: at}, nil
}

// settleApproval keeps a claimed approval when its change applied, with an
// audit event, and gives it back when it did not, so the requester can
// repeat the request without asking again.
func (s *server) settleApproval(r *http.Request, use *approvalUse, applied bool) {
	if use == nil {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if !applied {
		if store, ok := s.environmentChanges(); ok {
			if err := store.ReleaseApprovedChange(ctx, use.change.ID, use.at); err != nil {
				logCustomerFailure(s.log, "give back held change approval", err)
			}
		}
		return
	}
	if s.audit != nil {
		c := use.change
		s.audit.Emit(ctx, "environment.change_applied", &c.AccountID, map[string]any{
			"change": c.ID, "environment_id": c.EnvironmentID, "kind": string(c.Kind),
			"actor": configActor(r, actorAccount(r, state.Account{})),
		})
	}
}

// succeeded reports whether a recorded response status is a success; a
// handler that wrote nothing answered 200.
func succeeded(status int) bool {
	return status == 0 || (status >= 200 && status < 300)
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

package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) issueLifecycleAccess(w http.ResponseWriter, r *http.Request, acct state.Account) (state.IssueLifecycleAlertStore, state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return nil, app, false
	}
	if _, ok = s.issueStore(w, acct); !ok {
		return nil, app, false
	}
	st, ok := s.store.(state.IssueLifecycleAlertStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issue lifecycle alerts are unavailable"))
	}
	return st, app, ok
}

func (s *server) getIssueLifecycleAlertPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	st, app, ok := s.issueLifecycleAccess(w, r, acct)
	if !ok {
		return
	}
	out, err := st.GetIssueLifecycleAlertPolicy(r.Context(), app.ID, app.AccountID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) setIssueLifecycleAlertPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	st, app, ok := s.issueLifecycleAccess(w, r, acct)
	if !ok {
		return
	}
	var in api.UpdateIssueLifecycleAlertPolicyRequest
	if !decodeIssueBody(w, r, &in) {
		return
	}
	if _, err := api.NormalizeIssueLifecycleAlertPolicy(in.Environments, in.CooldownSeconds); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if !s.issueAlertEnvironmentsKnown(w, r, app.ID, in.Environments) {
		return
	}
	out, err := st.SetIssueLifecycleAlertPolicy(r.Context(), app.ID, app.AccountID, in)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// issueAlertEnvironmentsKnown refuses alert environments the app's issues
// can never carry; a standalone app files everything under "application"
// (Issues hunt r143). Stores without the lookup accept every name.
func (s *server) issueAlertEnvironmentsKnown(w http.ResponseWriter, r *http.Request, app string, environments []string) bool {
	lookup, ok := s.store.(interface {
		IssueAlertEnvironments(context.Context, string) ([]string, error)
	})
	if !ok || len(environments) == 0 {
		return true
	}
	known, err := lookup.IssueAlertEnvironments(r.Context(), app)
	if err != nil {
		writeIssueError(w, err)
		return false
	}
	for _, env := range environments {
		if !slices.Contains(known, env) {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("alert environment %q never matches this app's issues; use one of: %s", env, strings.Join(known, ", "))))
			return false
		}
	}
	return true
}

func (s *server) previewIssueLifecycleAlert(w http.ResponseWriter, r *http.Request, acct state.Account) {
	st, app, ok := s.issueLifecycleAccess(w, r, acct)
	if !ok {
		return
	}
	var in api.PreviewIssueLifecycleAlertRequest
	if !decodeIssueBody(w, r, &in) {
		return
	}
	out, err := st.PreviewIssueLifecycleAlert(r.Context(), app.ID, app.AccountID, in, time.Now().UTC())
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

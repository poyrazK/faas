package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s *definitionFixture) RollbackSandboxJobDefinition(ctx context.Context, owner, name string, req api.SandboxJobDefinitionRollback) (api.SandboxJobDefinition, error) {
	if owner != account {
		return api.SandboxJobDefinition{}, agentstore.ErrNotFound
	}
	if len(s.defs) != req.ExpectedCurrentRevision {
		return api.SandboxJobDefinition{}, agentstore.ErrSandboxJobDefinitionConflict
	}
	source, err := s.SandboxJobDefinition(ctx, owner, name, req.Revision)
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	source.RestoredFromRevision = source.Revision
	source.Revision = len(s.defs) + 1
	s.defs = append(s.defs, source)
	return source, nil
}

func TestSandboxJobDefinitionRollback(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	run := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}
	job, err := f.client.RunSandboxJobDefinition(ctx, "ci", "active", run)
	if err != nil || job.Definition == nil || job.Definition.Revision != 2 {
		t.Fatalf("start %+v %v", job, err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	f.tick(t)
	f.tick(t)
	req := api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2}
	d, err := f.client.RollbackSandboxJobDefinition(ctx, "ci", req)
	if err != nil || d.Revision != 3 || d.RestoredFromRevision != 1 || !d.Spec.SamePlan(s.defs[0].Spec) ||
		len(f.store.sessions) != 1 || f.jobs.job.State != api.SandboxJobRunning || f.jobs.job.Request.Definition.Revision != 2 ||
		!slices.Contains(f.audits, "sandbox.job_definition.rolled_back") {
		t.Fatalf("rollback %+v %v, active job %+v", d, err, f.jobs.job.View())
	}
	_, err = f.client.RollbackSandboxJobDefinition(ctx, "ci", req)
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Status != 409 || remote.Problem.Code != api.CodeSandboxJobDefinitionConflict || len(s.defs) != 3 {
		t.Fatalf("stale rollback %v", err)
	}
	latest, err := f.client.GetSandboxJobDefinition(ctx, "ci", 0)
	if err != nil || latest.RestoredFromRevision != 1 || latest.Revision != 3 {
		t.Fatalf("latest %+v %v", latest, err)
	}
	check, err := f.client.CheckSandboxJobDefinition(ctx, "ci", run)
	if err != nil || check.Definition.Revision != 3 || check.Steps[0].Name != "test" {
		t.Fatalf("latest check %+v %v", check, err)
	}
	run.Revision = 2
	check, err = f.client.CheckSandboxJobDefinition(ctx, "ci", run)
	if err != nil || check.Definition.Revision != 2 || check.Steps[0].Name != "prepare" {
		t.Fatalf("pinned check %+v %v", check, err)
	}
	if done := f.finish(t); done.State != api.SandboxJobSucceeded || done.Definition.Revision != 2 ||
		!slices.Equal(f.commands, []string{"private-prepare", "private-new"}) || len(f.store.sessions) != 1 {
		t.Fatalf("active job %+v commands %v", done, f.commands)
	}
}

func TestSandboxJobDefinitionRollbackValidation(t *testing.T) {
	f, s := newRevisionHistory(t)
	for _, body := range []string{`{}`, `{"revision":1}`, `{"expected_current_revision":2}`, `{"revision":0,"expected_current_revision":2}`,
		`{"revision":2,"expected_current_revision":2}`, `{"revision":1,"expected_current_revision":257}`,
		`{"revision":1,"expected_current_revision":2,"spec":{"command":["override"]}}`, `{"revision":1,"expected_current_revision":2,"_restored_from_revision":1}`} {
		r := httptest.NewRequest(http.MethodPost, "/rollback", strings.NewReader(body))
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.RollbackJobDefinition(w, r, pro())
		if w.Code != 400 {
			t.Fatalf("accepted %s, got %d %s", body, w.Code, w.Body)
		}
	}
	req := api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2}
	_, err := f.client.RollbackSandboxJobDefinition(t.Context(), "missing", req)
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Status != 404 || len(s.defs) != 2 || len(f.store.sessions) != 0 {
		t.Fatalf("missing definition %v", err)
	}
}

func TestSandboxJobDefinitionRollbackRevalidates(t *testing.T) {
	for _, tc := range []string{"plan", "network", "secret", "template", "retry budget"} {
		t.Run(tc, func(t *testing.T) {
			f, s := newRevisionHistory(t)
			spec := &s.defs[0].Spec
			switch tc {
			case "plan":
				spec.TimeoutSeconds = api.SandboxExecTimeoutMaxSec[pro().Plan.PlanIndex()] + 1
			case "network":
				f.h.WebNetwork, f.h.EgressPolicy = true, true
				f.store.egress = agentstore.SandboxEgressPolicy{Deny: []string{"blocked.example.com"}}
				spec.Network = &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"blocked.example.com"}}
			case "secret":
				spec.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "demo/test/KEY"}}
				f.h.JobSecrets = &sandboxes.SandboxJobSecretService{Enabled: true, Vault: &agentstore.Store{}, Authorize: func(*http.Request) *api.Problem {
					return api.NewProblem(403, api.CodeForbidden, "Missing access", "secrets read required")
				}}
			case "template":
				spec.Template = "retired"
			case "retry budget":
				spec.Steps[0].RetryMinRuntimeSeconds = 21
			}
			_, err := f.client.RollbackSandboxJobDefinition(t.Context(), "ci", api.SandboxJobDefinitionRollback{Revision: 1, ExpectedCurrentRevision: 2})
			var remote *api.APIError
			if !errors.As(err, &remote) || len(s.defs) != 2 || len(f.store.sessions) != 0 || slices.Contains(f.audits, "sandbox.job_definition.rolled_back") {
				t.Fatalf("rollback bypassed preflight %v", err)
			}
			if tc == "network" && remote.Problem.Code != api.CodeSandboxJobDomainDenied || tc == "secret" && remote.Problem.Status != 403 {
				t.Fatalf("wrong failure %+v", remote.Problem)
			}
		})
	}
}

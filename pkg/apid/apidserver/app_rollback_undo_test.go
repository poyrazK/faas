package apidserver

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppRollbackUndoAPI(t *testing.T) {
	old := routeProbeChallengeDelay
	routeProbeChallengeDelay = 0
	t.Cleanup(func() { routeProbeChallengeDelay = old })
	for _, name := range []string{"verified", "superseded"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
			target, current := deploy(), deploy()
			base := "/v1/apps/" + app.Slug + "/rollback"
			response := e.do(t, http.MethodPost, base, api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID}, nil)
			var receipt api.DeploymentResponse
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &receipt) != nil || receipt.RollbackOperation == nil {
				t.Fatalf("rollback %d %s", response.Code, response.Body)
			}
			source := receipt.RollbackOperation.ID
			read := func(id string) api.RollbackOperation {
				t.Helper()
				op, err := e.store.GetCheckedRollback(ctx, app.AccountID, app.ID, id)
				if err != nil {
					t.Fatal(err)
				}
				return op
			}
			sweep := func() {
				t.Helper()
				if err := e.s.checkedRollbackSweep(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.store.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			sweep()
			path := base + "s/" + source + "/undo"
			preview := func() api.AppRollbackUndoPreview {
				t.Helper()
				var p api.AppRollbackUndoPreview
				r := e.do(t, http.MethodGet, path+"/preview", nil, nil)
				if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &p) != nil || r.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("preview %d %s", r.Code, r.Body)
				}
				return p
			}
			post := func(body any, status int) api.RollbackOperation {
				t.Helper()
				var op api.RollbackOperation
				r := e.do(t, http.MethodPost, path, body, nil)
				if r.Code != status || status == 202 && json.Unmarshal(r.Body.Bytes(), &op) != nil {
					t.Fatalf("undo want %d got %d %s", status, r.Code, r.Body)
				}
				return op
			}
			p := preview()
			if !p.Ready || p.OperationID != source || p.AuditID == "" || p.AuditID != read(source).AuditID || p.UndoUntil == nil || p.LayerBytes != 4096 || p.TargetDeploymentID != current.ID || p.CurrentDeploymentID != target.ID {
				t.Fatalf("preview %+v", p)
			}
			post(api.AppRollbackUndoRequest{}, 400)
			post(map[string]any{"expected_audit_id": p.AuditID, "restore_databases": true}, 400)
			post(api.AppRollbackUndoRequest{ExpectedAuditID: "wrong"}, 409)
			post(api.AppRollbackUndoRequest{ExpectedAuditID: p.AuditID, VerifyBeforeCutover: true}, 400)
			if read(source).UndoOperationID != "" {
				t.Fatal("preview or rejected request consumed undo")
			}
			assertPromotionWeights(t, e, target, current, 0)
			req := api.AppRollbackUndoRequest{ExpectedAuditID: p.AuditID}
			if name == "superseded" {
				newer := deploy()
				if got := preview(); got.Ready || got.BlockerCode == "" {
					t.Fatalf("stale preview %+v", got)
				}
				post(req, 409)
				assertPromotionWeights(t, e, newer, current, 0)
				return
			}
			e.s.WithRouteProbes(preparedRollbackSender{check: func(slug, id, token, method, path string) (int, bool, error) {
				if id != current.ID || path != "/ready" {
					t.Errorf("wrong probe %s %s", id, path)
				}
				return 204, true, nil
			}})
			req.Verify, req.VerifyBeforeCutover = true, true
			op := post(req, 202)
			if op.UndoOf != source || op.TargetDeploymentID != current.ID || op.CurrentDeploymentID != target.ID || op.Verification == nil || op.PreCutoverHealth == nil || read(source).UndoOperationID != op.ID {
				t.Fatalf("receipt %+v", op)
			}
			post(req, 409)
			if got := preview(); got.Ready || got.UndoOperationID != op.ID {
				t.Fatalf("duplicate preview %+v", got)
			}
			if op.Status == "preparing" {
				if err := e.store.MarkDeploymentLive(ctx, current.ID); err != nil {
					t.Fatal(err)
				}
			}
			sweep()
			sweep()
			final := read(op.ID)
			if final.Status != "complete" || final.UndoOf != source || !final.PassedPreCutover() || final.Verification == nil || final.Verification.Current == nil || final.Verification.Current.Status != "checking" {
				t.Fatalf("final %+v", final)
			}
			assertPromotionWeights(t, e, target, current, 100)
		})
	}
}

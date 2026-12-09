package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestCmdTrafficPromoteVerifiesAndResumesWithoutReplayingPatch(t *testing.T) {
	const candidate = "22222222-2222-4222-8222-222222222222"
	const predecessor = "11111111-1111-4111-8111-111111111111"
	const appID = "33333333-3333-4333-8333-333333333333"
	const prefix = "/v1/apps/my-app/deployment-promotions/"
	var accepted atomic.Pointer[api.DeploymentPromotionReceipt]
	var patches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/my-app":
			main.WriteJSONTest(w, api.AppResponse{Slug: "my-app", ID: appID})
		case "GET /v1/deployments/" + candidate:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: candidate, AppID: appID, Scope: "default", TrafficPercent: 0, Status: main.StatusLive})
		case "GET /v1/deployments/" + predecessor:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: predecessor, AppID: appID, Scope: "default", TrafficPercent: 100, Status: main.StatusLive})
		case "PATCH /v1/deployments/" + candidate + "/traffic":
			patches.Add(1)
			id := r.Header.Get(api.DeploymentPromotionAttemptHeader)
			var req api.UpdateDeploymentTrafficRequest
			if !api.ValidDeploymentAttemptID(id) || json.NewDecoder(r.Body).Decode(&req) != nil || req.ExpectedServingDeploymentID == nil || *req.ExpectedServingDeploymentID != predecessor {
				t.Error("missing bound traffic guard")
				w.WriteHeader(400)
				return
			}
			hash, err := api.DeploymentPromotionRequestHash(candidate, req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			accepted.Store(&api.DeploymentPromotionReceipt{AttemptID: id, AppID: appID, DeploymentID: candidate, ExpectedServingDeploymentID: predecessor, Scope: "default", RequestHash: hash, AcceptedAt: time.Now()})
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		default:
			receipt := accepted.Load()
			if receipt != nil && r.Method == http.MethodGet && r.URL.Path == prefix+receipt.AttemptID {
				main.WriteJSONTest(w, receipt)
				return
			}
			if receipt != nil && r.Method == http.MethodPost && r.URL.Path == prefix+receipt.AttemptID+"/verify" {
				var req api.PromotionServingVerificationRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("invalid serving verification body")
					w.WriteHeader(400)
					return
				}
				result := api.PromotionServingVerification{Status: api.PromotionServingFailed, ExpectedDeploymentID: candidate,
					ObservedDeploymentID: candidate, HTTPStatus: 503, URL: "https://my-app.gregale.app/healthz", CheckedAt: time.Now()}
				if req.Predecessor {
					result.Status, result.ExpectedDeploymentID, result.ObservedDeploymentID, result.HTTPStatus = api.PromotionServingVerified, predecessor, predecessor, 200
				}
				main.WriteJSONTest(w, result)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	code := main.CmdTraffic([]string{"promote", "--app", "my-app", "--deployment", candidate, "--if-serving", predecessor, "--verify-production"})
	if code != 1 || accepted.Load() == nil || !strings.Contains(stdout.String(), "HTTP 503 from "+candidate) ||
		!strings.Contains(stdout.String(), "release rollback --app my-app --from-promotion "+accepted.Load().AttemptID) {
		t.Fatalf("promoted but failed check: exit=%d output=%s", code, stdout.String())
	}
	code = main.CmdTraffic([]string{"verify", "--app", "my-app", "--attempt", accepted.Load().AttemptID, "--predecessor"})
	if code != 0 || patches.Load() != 1 || !strings.Contains(stdout.String(), "HTTP 200 from "+predecessor) {
		t.Fatalf("resumed check: exit=%d patches=%d output=%s", code, patches.Load(), stdout.String())
	}
}

func TestCmdTrafficPromoteResolvesRevisionAndSetsOneHundredPercent(t *testing.T) {
	const deploymentID = "0123456789abcdef0123456789abcdef"
	var patchHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/my-app/deployments":
			main.WriteJSONTest(w, api.DeploymentListResponse{Items: []api.DeploymentResponse{{
				ID: deploymentID, Revision: 44, Status: main.StatusLive, TrafficPercent: 0,
			}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+deploymentID:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: deploymentID, Revision: 44, Status: main.StatusLive, TrafficPercent: 0})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/deployments/"+deploymentID+"/traffic":
			patchHits.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read promotion body: %v", err)
			}
			if got, want := string(body), `{"traffic_percent":100}`; got != want {
				t.Fatalf("promotion body = %q, want %q", got, want)
			}
			main.WriteJSONTest(w, api.DeploymentResponse{ID: deploymentID, Revision: 44, Status: main.StatusLive, TrafficPercent: 100})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdTraffic([]string{"promote", "--app", "my-app", "--deployment", "v44"}); code != 0 {
		t.Fatalf("traffic promote exit = %d, want 0", code)
	}
	if patchHits.Load() != 1 {
		t.Fatalf("promotion PATCH hits = %d, want 1", patchHits.Load())
	}
	if want := "Promoted v44: 0% → 100% production traffic."; !strings.Contains(stdout.String(), want) {
		t.Fatalf("promotion output missing %q\nfull output: %s", want, stdout.String())
	}
}

func TestCmdTrafficPromoteIfServingSendsExpectedRevision(t *testing.T) {
	const candidateID = "0123456789abcdef0123456789abcdef"
	const stableID = "fedcba9876543210fedcba9876543210"
	var patchHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/my-app/deployments":
			main.WriteJSONTest(w, api.DeploymentListResponse{Items: []api.DeploymentResponse{
				{ID: candidateID, Revision: 44, Status: main.StatusLive, TrafficPercent: 0},
				{ID: stableID, Revision: 43, Status: main.StatusLive, TrafficPercent: 100},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+candidateID:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: candidateID, Revision: 44, Status: main.StatusLive, TrafficPercent: 0})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+stableID:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: stableID, Revision: 43, Status: main.StatusLive, TrafficPercent: 100})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/deployments/"+candidateID+"/traffic":
			patchHits.Add(1)
			var req api.UpdateDeploymentTrafficRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode promotion body: %v", err)
			}
			if req.TrafficPercent != 100 || req.ExpectedServingDeploymentID == nil || *req.ExpectedServingDeploymentID != stableID {
				t.Errorf("promotion body = %+v, want traffic=100 expected=%s", req, stableID)
			}
			main.WriteJSONTest(w, api.DeploymentResponse{ID: candidateID, Revision: 44, Status: main.StatusLive, TrafficPercent: 100})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdTraffic([]string{"promote", "--app", "my-app", "--deployment", "v44", "--if-serving", "v43"}); code != 0 {
		t.Fatalf("conditional traffic promote exit = %d, want 0", code)
	}
	if patchHits.Load() != 1 {
		t.Fatalf("conditional promotion PATCH hits = %d, want 1", patchHits.Load())
	}
	if !strings.Contains(stdout.String(), "Promoted v44: 0% → 100% production traffic.") {
		t.Fatalf("conditional promotion output: %s", stdout.String())
	}
}

func TestCmdTrafficPromoteAlreadyAtOneHundredIsIdempotentJSON(t *testing.T) {
	const deploymentID = "0123456789abcdef0123456789abcdef"
	var patchHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+deploymentID:
			main.WriteJSONTest(w, api.DeploymentResponse{ID: deploymentID, Revision: 44, Status: main.StatusLive, TrafficPercent: 100})
		case r.Method == http.MethodPatch:
			patchHits.Add(1)
			http.Error(w, "unexpected mutation", http.StatusInternalServerError)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	stdout, restore := main.CaptureStdout(t)
	defer restore()
	previousJSON := (*main.JsonOutput)
	(*main.JsonOutput) = true
	defer func() { (*main.JsonOutput) = previousJSON }()
	if code := main.CmdTrafficPromote([]string{"--deployment", deploymentID}); code != 0 {
		t.Fatalf("traffic promote retry exit = %d, want 0", code)
	}
	if patchHits.Load() != 0 {
		t.Fatalf("idempotent promotion made %d PATCH requests, want 0", patchHits.Load())
	}
	var receipt main.TrafficPromotionReceipt
	if err := json.Unmarshal([]byte(stdout.String()), &receipt); err != nil {
		t.Fatalf("decode promotion receipt: %v\noutput: %s", err, stdout.String())
	}
	if !receipt.AlreadyPromoted || receipt.FromPercent != 100 || receipt.ToPercent != 100 {
		t.Fatalf("promotion receipt = %+v", receipt)
	}
	if receipt.Deployment.Revision != 44 || receipt.Deployment.TrafficPercent != 100 {
		t.Fatalf("promotion deployment = %+v", receipt.Deployment)
	}
}

func TestCmdTrafficPromoteRejectsNonLiveDeploymentBeforePatch(t *testing.T) {
	const deploymentID = "0123456789abcdef0123456789abcdef"
	var patchHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patchHits.Add(1)
		}
		main.WriteJSONTest(w, api.DeploymentResponse{ID: deploymentID, Revision: 44, Status: "building", TrafficPercent: 0})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	oldErr := (*main.OsStderr)
	(*main.OsStderr) = io.Discard
	defer func() { (*main.OsStderr) = oldErr }()
	if code := main.CmdTrafficPromote([]string{"--deployment", deploymentID}); code == 0 {
		t.Fatal("traffic promote accepted a non-live deployment")
	}
	if patchHits.Load() != 0 {
		t.Fatalf("non-live promotion made %d PATCH requests, want 0", patchHits.Load())
	}
}

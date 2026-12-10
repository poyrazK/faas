package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectsEnvironmentPromoteWaitReturnsSingleJSONReceipt(t *testing.T) {
	resetJSONOut(t)
	oldOut, oldErr := osStdout, osStderr
	var out, errOut bytes.Buffer
	osStdout, osStderr = &out, &errOut
	jsonOutput = true
	t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, false })

	oldInterval := projectEnvironmentPromotionPollInterval
	projectEnvironmentPromotionPollInterval = time.Millisecond
	t.Cleanup(func() { projectEnvironmentPromotionPollInterval = oldInterval })

	statusCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/promotion-preview"):
			if r.URL.Query().Get("verify") != "true" || r.URL.Query().Get("sync_config") != "true" {
				t.Error("health mode missing from preview query")
			}
			writeJSONTest(w, api.ProjectEnvironmentPromotionPreviewResponse{
				ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
				CanPromote: true, PromotionHash: "hash", PromotionToken: "token",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/promote"):
			w.WriteHeader(http.StatusAccepted)
			writeJSONTest(w, api.ProjectEnvironmentPromotionResponse{
				Status: "running", PromotionID: "prom-1", ProjectSlug: "shop", FromEnvironment: "staging",
				ToEnvironment: "production", PromotionHash: "hash",
				Workloads: []api.ProjectEnvironmentPromotionWorkloadResponse{{WorkloadSlug: "api", Status: "promoted"}},
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/promotions/prom-1"):
			statusCalls++
			status := "running"
			verification := "verifying"
			if statusCalls > 1 {
				status = "succeeded"
				verification = "verified"
			}
			writeJSONTest(w, api.ProjectEnvironmentPromotionStatusResponse{
				PromotionID: "prom-1", ProjectSlug: "shop", FromEnvironment: "staging",
				ToEnvironment: "production", PromotionHash: "hash", Status: status,
				VerificationStatus: verification,
				Workloads:          []api.ProjectEnvironmentPromotionStatusWorkloadResponse{{WorkloadSlug: "api", Status: "promoted", VerificationStatus: verification}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "production", "--yes", "--sync-config", "--verify", "--wait", "--progress", "--timeout", "1"}); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", code, errOut.String())
	}
	if statusCalls != 2 {
		t.Fatalf("status calls = %d, want 2", statusCalls)
	}
	var receipt projectEnvironmentPromotionWaitReceipt
	decoder := json.NewDecoder(&out)
	if err := decoder.Decode(&receipt); err != nil {
		t.Fatalf("decode receipt: %v; output=%q", err, out.String())
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("JSON output contains more than one document: err=%v output=%q", err, out.String())
	}
	if !receipt.Succeeded || receipt.TimedOut || receipt.Promotion.Status != "succeeded" {
		t.Fatalf("receipt = %+v, want succeeded non-timeout", receipt)
	}
	if errOut.Len() != 0 {
		t.Fatalf("JSON progress leaked to stderr: %q", errOut.String())
	}
}

func TestProjectsEnvironmentPromoteFailedHealthReceipt(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "json"}[asJSON], func(t *testing.T) {
			resetJSONOut(t)
			oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
			var out, errOut bytes.Buffer
			osStdout, osStderr, jsonOutput = &out, &errOut, asJSON
			t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/promotion-preview") {
					writeJSONTest(w, api.ProjectEnvironmentPromotionPreviewResponse{ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", CanPromote: true, PromotionToken: "token"})
					return
				}
				writeJSONTest(w, api.ProjectEnvironmentPromotionResponse{PromotionID: "failed-health", ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production", Status: "failed"})
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "production", "--yes", "--sync-config", "--verify"}); code != 1 {
				t.Fatalf("failed promotion exit=%d output=%s errors=%s", code, &out, &errOut)
			}
			if strings.Contains(out.String(), "Promoted shop") {
				t.Fatal("failed promotion reported success")
			}
		})
	}
}

func TestWaitForProjectEnvironmentPromotionTimesOutWithLastStatus(t *testing.T) {
	oldInterval := projectEnvironmentPromotionPollInterval
	projectEnvironmentPromotionPollInterval = time.Millisecond
	t.Cleanup(func() { projectEnvironmentPromotionPollInterval = oldInterval })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONTest(w, api.ProjectEnvironmentPromotionStatusResponse{
			PromotionID: "prom-1", ProjectSlug: "shop", ToEnvironment: "production", Status: "running",
		})
	}))
	defer srv.Close()

	status, timedOut, err := waitForProjectEnvironmentPromotion(
		context.Background(), NewClient(srv.URL, "test-token"), "shop", "production", "prom-1",
		10*time.Millisecond, api.ProjectEnvironmentPromotionStatusResponse{PromotionID: "prom-1", ProjectSlug: "shop", ToEnvironment: "production", Status: "running"}, nil,
	)
	if err != nil {
		t.Fatalf("wait error = %v", err)
	}
	if !timedOut || status.Status != "running" {
		t.Fatalf("status=%+v timedOut=%v, want running/true", status, timedOut)
	}
}

func TestPromotionSchemaCommandRequiresAdmissionSupport(t *testing.T) {
	for _, serverSupportsAdmission := range []bool{false, true} {
		name := "preview-only server"
		if serverSupportsAdmission {
			name = "admission-aware server"
		}
		t.Run(name, func(t *testing.T) {
			resetJSONOut(t)
			oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
			var out, errOut bytes.Buffer
			osStdout, osStderr, jsonOutput = &out, &errOut, true
			t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })

			const database = "33333333-3333-4333-8333-333333333333"
			manifest := api.ProjectPromotionPostgresSchemaManifest{
				SchemaVersion: 1,
				ProjectID:     "11111111-1111-4111-8111-111111111111",
				EnvironmentID: "22222222-2222-4222-8222-222222222222",
				Databases:     []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: database, SHA256: strings.Repeat("a", 64)}},
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "baseline.json")
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			gate := api.ProjectPromotionPostgresSchemaGate{
				Status: "match", Code: "postgres_schema_matches_baselines",
				Databases: []api.ProjectPromotionPostgresSchemaRow{{DatabaseID: database, Status: "match"}},
			}
			if serverSupportsAdmission {
				gate.ManifestSHA256 = manifest.Fingerprint()
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/promotion-preview"):
					if r.URL.Query().Get("postgres_schema_baselines") != string(raw) {
						t.Error("preview did not send the reviewed manifest")
					}
					writeJSONTest(w, api.ProjectEnvironmentPromotionPreviewResponse{
						ProjectSlug: "shop", FromEnvironment: "staging", ToEnvironment: "production",
						CanPromote: true, PromotionHash: "hash", PromotionToken: "gated-token", PostgresSchema: &gate,
					})
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/promote"):
					if !serverSupportsAdmission {
						t.Error("a preview-only server received a promotion")
					}
					var req api.PromoteProjectEnvironmentRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PromotionToken != "gated-token" {
						t.Errorf("wrong reviewed token: %v", err)
					}
					w.WriteHeader(http.StatusAccepted)
					writeJSONTest(w, api.ProjectEnvironmentPromotionResponse{PromotionID: "promotion", ProjectSlug: "shop", ToEnvironment: "production", Status: "running"})
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/promotions/promotion"):
					writeJSONTest(w, api.ProjectEnvironmentPromotionStatusResponse{
						PromotionID: "promotion", ProjectSlug: "shop", ToEnvironment: "production", Status: "succeeded",
						SchemaReceipt: &api.ProjectPromotionPostgresSchemaReceipt{
							Admission: api.ProjectPromotionPostgresSchemaObservation{CheckedAt: time.Now(), Verdict: gate},
						},
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "production", "--postgres-schema-baselines", file, "--yes", "--wait"})
			if serverSupportsAdmission {
				var receipt projectEnvironmentPromotionWaitReceipt
				if code != 0 || json.Unmarshal(out.Bytes(), &receipt) != nil || !receipt.Succeeded ||
					receipt.Promotion.SchemaReceipt == nil || receipt.Promotion.SchemaReceipt.Admission.Verdict.ManifestSHA256 != manifest.Fingerprint() {
					t.Fatalf("exit %d, expected admission receipt: %s %s", code, out.String(), errOut.String())
				}
			} else if code != 1 || !strings.Contains(out.String(), "postgres_schema_admission_unavailable") {
				t.Fatalf("exit %d, expected unsupported admission error: %s %s", code, out.String(), errOut.String())
			}
		})
	}
}

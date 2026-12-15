package imaged

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

func TestPRPreviewResponseVerifiesAtCutover(t *testing.T) {
	const contractSource = "version: 1\npreview_response_check: health\nchecks:\n  - name: health\n    http: {path: /healthz}\n"
	contract, err := verifycontract.ParseYAML([]byte(contractSource))
	if err != nil {
		t.Fatal(err)
	}
	canonical, digest, err := contract.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{http.StatusOK, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			ctx := t.Context()
			release, preview, set, store := readyPRPreviewCandidate(t, digest)
			if _, err := store.PutAppVerificationContract(ctx, state.VerificationContract{
				AppID: preview.ID, AccountID: preview.AccountID, Contract: canonical, SHA256: digest, CheckCount: 1,
			}, nil); err != nil {
				t.Fatal(err)
			}
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				token := r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)
				if token == "" || r.Method != http.MethodGet {
					t.Errorf("invalid candidate probe: %s %s", r.Method, r.URL.Path)
					http.Error(w, "candidate authorization required", http.StatusForbidden)
					return
				}
				if r.URL.Path != "/ready" && r.URL.Path != "/healthz" {
					t.Errorf("unexpected candidate path %q", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set(apihostingreceipt.ServedDeploymentHeader, release.ID)
				w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(release.ID, token))
				if r.URL.Path == "/ready" {
					w.WriteHeader(http.StatusOK)
					return
				}
				if origin := os.Getenv("GREGALE_TEST_PREVIEW_FASTAPI_URL"); origin != "" {
					url := fmt.Sprintf("%s/releases/%s/healthz/%d", origin, release.ID, code)
					req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
					if err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					req.Header.Set("X-Fixture-Authorization", "private-preview")
					response, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					defer response.Body.Close()
					body, err := io.ReadAll(io.LimitReader(response.Body, 1024))
					var answer struct {
						Release string `json:"release"`
					}
					if err != nil || response.StatusCode != code || json.Unmarshal(body, &answer) != nil ||
						strings.ReplaceAll(answer.Release, "-", "") != strings.ReplaceAll(release.ID, "-", "") {
						t.Errorf("private FastAPI response = %d %q, %v", response.StatusCode, body, err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					w.WriteHeader(response.StatusCode)
					return
				}
				w.WriteHeader(code)
			}))
			defer gateway.Close()
			verifier := apihostingreceipt.Verifier{BaseURL: gateway.URL, Authorize: func(context.Context, string, string, time.Time) error { return nil }}
			contracts := ContractVerification{Verifier: verifier, Store: store, Released: func(platformflags.Subject) bool { return true }}
			handler := New(store, &fakeNotifier{}, fakePuller{}, &fakeBuilder{}, "./init", t.TempDir(), silentLogger()).WithHostingSmoke(
				func(ctx context.Context, app state.App, dep state.Deployment) (apihostingreceipt.SmokeResult, error) {
					smoke, err := VerifyHostingDeployment(ctx, verifier, app, dep)
					if err != nil {
						return smoke, err
					}
					return ApplyVerificationContract(ctx, contracts, app, dep, smoke)
				})
			handler.HandleNotification(ctx, db.Notification{Channel: db.NotifySnapshotWritten,
				Payload: fmt.Sprintf(`{"deployment_id":%q,"storage_key":%q,"mem_bytes":268435456,"vmstate_bytes":40960,"fc_version":"firecracker-1.10"}`, release.ID, "snap/"+release.ID+"/mem")})

			env, err := store.PRPreviewEnvironmentByRoot(ctx, preview.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := state.ReadNativePRPreviewVerification(ctx, store, env.Set, env.Members, "gregale.dev")
			verified := code == http.StatusOK
			if err != nil || got == nil || !got.Matches(preview.Slug, set.CommitSHA, release.ID) || got.HTTPStatus != code ||
				got.Verified != verified || got.CheckedPath != "/healthz" || (got.ReviewURL != "") != verified {
				t.Fatalf("preview proof = %+v (%v); members=%+v", got, err, env.Members)
			}
			set.CommitSHA = strings.Repeat("b", 40)
			if err := store.PutPRPreviewSet(ctx, set); err != nil {
				t.Fatal(err)
			}
			env, err = store.PRPreviewEnvironmentByRoot(ctx, preview.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stale, err := state.ReadNativePRPreviewVerification(ctx, store, env.Set, env.Members, "gregale.dev"); err != nil || stale != nil {
				t.Fatalf("new head inherited old proof %+v, %v", stale, err)
			}
		})
	}
}

func readyPRPreviewCandidate(t *testing.T, digest string) (state.Deployment, state.App, state.PRPreviewSet, *state.MemStore) {
	t.Helper()
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "native-preview@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "pr-42-api", PreviewOfSlug: "api",
		PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true, Status: state.AppActive,
		Type: state.AppTypeApp, RAMMB: 256, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/api", PRNumber: 42, CommitSHA: head,
		RootAppID: preview.ID, MemberAppIDs: []string{preview.ID}}
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	stages, err := json.Marshal(state.StageState{PreviewResponseContractSHA: digest})
	if err != nil {
		t.Fatal(err)
	}
	release, err := store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview,
		PRNumber: 42, CommitSHA: head, Scope: api.DefaultEnvScope, StageState: stages,
		OverrideHealthcheck: json.RawMessage(`{"path":"/ready"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, release.ID, state.DeploySnapshotting, ""); err != nil {
		t.Fatal(err)
	}
	return release, preview, set, store
}

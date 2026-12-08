package sandboxes_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const checkoutSHA = "0123456789abcdef0123456789abcdef01234567"
const checkoutRequest = `{"repository":"octocat/private","ref":"refs/heads/main","installation_id":7}`

func checkoutTarball(t *testing.T, files ...string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	zip := gzip.NewWriter(&buffer)
	tw := tar.NewWriter(zip)
	for _, name := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: 2}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func checkoutSource(archive []byte) sandboxes.CheckoutArchive {
	return sandboxes.CheckoutArchive{Body: io.NopCloser(bytes.NewReader(archive)), Repository: "octocat/private", Ref: "refs/heads/main",
		Receipt: func() (string, bool) { return checkoutSHA, false }}
}

func TestCheckoutPublishesVerifiedSource(t *testing.T) {
	f := newFixture(t)
	sb, code := f.create(t, pro(), `{"preset":"claude-code"}`)
	if code != http.StatusCreated {
		t.Fatalf("create returned %d", code)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	archive := checkoutTarball(t, "octocat-private-0123456/README.md")
	f.h.OpenCheckout = func(_ context.Context, acct state.Account, req api.SandboxCheckoutRequest, limit int64) (sandboxes.CheckoutArchive, *api.Problem) {
		want := api.SandboxCheckoutRequest{Repository: "octocat/private", Ref: "refs/heads/main", InstallationID: 7}
		if acct.ID != account || req != want || limit <= 0 {
			t.Fatalf("source requested for %s with %+v and limit %d", acct.ID, req, limit)
		}
		return checkoutSource(archive), nil
	}
	var published string
	f.h.PublishCheckout = func(_ context.Context, id, token, dir string, body io.Reader) error {
		claims, err := f.signer.Verify(token, f.now)
		if id != sb.ID || err != nil || claims.SandboxID != id || claims.AccountID != account || claims.WorkspaceMaxBytes <= 0 {
			t.Fatalf("wrong workspace authorization for %s: %+v, %v", id, claims, err)
		}
		got, err := io.ReadAll(body)
		if err != nil || !bytes.Equal(got, archive) {
			t.Fatalf("archive published differs from validated source: %v", err)
		}
		published = dir
		return nil
	}
	f.store.sessions[0].RequiresAppRead = true
	if code := f.call(t, f.h.Checkout, pro(), http.MethodPost, "", checkoutRequest, sb.ID, nil); code != http.StatusForbidden || published != "" {
		t.Fatalf("protected checkout = %d, directory %q", code, published)
	}
	f.store.sessions[0].RequiresAppRead = false
	var got api.SandboxCheckout
	code = f.call(t, f.h.Checkout, pro(), http.MethodPost, "", checkoutRequest, sb.ID, &got)
	if code != http.StatusOK || !strings.HasPrefix(published, "checkout-") || got.SandboxID != sb.ID ||
		got.Repository != "octocat/private" || got.Ref != "refs/heads/main" || got.CommitSHA != checkoutSHA ||
		got.Workdir != path.Join("/workspace", published, "octocat-private-0123456") {
		t.Fatalf("checkout = %d %+v, published %q", code, got, published)
	}
	first := published
	if code := f.call(t, f.h.Checkout, pro(), http.MethodPost, "", checkoutRequest, sb.ID, nil); code != http.StatusOK || published == first {
		t.Fatalf("second checkout returned %d and published to %q after %q", code, published, first)
	}
}

func TestCheckoutRejectsInvalidSourcesAndInaccessibleSandboxes(t *testing.T) {
	valid := checkoutTarball(t, "root/file")
	mixed := checkoutTarball(t, "root/file", "other/file")
	for _, tt := range []struct {
		name    string
		acct    state.Account
		state   string
		tenant  string
		archive []byte
		receipt func() (string, bool)
		stream  error
		want    string
	}{
		{name: "other account", acct: state.Account{ID: tenant, Plan: api.PlanPro}, state: agentstore.SandboxReady, want: api.CodeSandboxNotFound},
		{name: "session starting", acct: pro(), state: agentstore.SandboxQueued, want: api.CodeSandboxNotReady},
		{name: "tenant", acct: pro(), state: agentstore.SandboxReady, tenant: tenant, want: api.CodeSandboxUnsupported},
		{name: "broken gzip", acct: pro(), state: agentstore.SandboxReady, archive: valid[:len(valid)-4], want: api.CodeSourceRefUnavailable},
		{name: "mixed roots", acct: pro(), state: agentstore.SandboxReady, archive: mixed, want: api.CodeSourceRefUnavailable},
		{name: "invalid commit", acct: pro(), state: agentstore.SandboxReady, archive: valid, receipt: func() (string, bool) { return "main", false }, want: api.CodeSourceRefUnavailable},
		{name: "unknown ref", acct: pro(), state: agentstore.SandboxReady, archive: valid, stream: api.ErrInvalidRef("unknown"), want: api.CodeInvalidRef},
		{name: "truncated stream", acct: pro(), state: agentstore.SandboxReady, archive: valid, receipt: func() (string, bool) { return checkoutSHA, true }, want: api.CodeValidation},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
			f.store.sessions[0].State, f.store.sessions[0].TenantID = tt.state, tt.tenant
			f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
				if tt.archive == nil {
					t.Fatal("requested GitHub source for an inaccessible sandbox")
				}
				source := checkoutSource(tt.archive)
				if tt.stream != nil {
					source.Body = io.NopCloser(iotest.ErrReader(tt.stream))
				}
				if tt.receipt != nil {
					source.Receipt = tt.receipt
				}
				return source, nil
			}
			f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error {
				t.Fatal("published rejected source")
				return nil
			}
			var prob api.Problem
			if code := f.call(t, f.h.Checkout, tt.acct, http.MethodPost, "", checkoutRequest, sb.ID, &prob); prob.Code != tt.want || code < 400 {
				t.Fatalf("checkout returned %d %+v, want %q", code, prob, tt.want)
			}
		})
	}
}

func TestCheckoutStagesBeforePublishAndCleansUpOnFailure(t *testing.T) {
	const base = "/v1/sandboxes/example"
	for _, failing := range []string{"", "/workspace:hydrate", "/files:rename"} {
		t.Run("failure="+failing, func(t *testing.T) {
			var seen []string
			var stage string
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				op := strings.TrimPrefix(r.URL.Path, base)
				seen = append(seen, op)
				if r.Header.Get("Authorization") != "Bearer session-only" || r.Method != http.MethodPost {
					t.Error("workspace request did not use the sandbox session token")
				}
				switch op {
				case "/workspace:hydrate":
					body, _ := io.ReadAll(r.Body)
					stage = r.URL.Query().Get("path")
					if !strings.HasPrefix(stage, ".checkout-dir-") || string(body) != "archive" || r.Header.Get("Content-Type") != "application/gzip" {
						t.Error("archive was not uploaded to the staging directory")
					}
				case "/files:rename", "/files:remove":
					var args map[string]any
					if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
						t.Error(err)
					}
					if op == "/files:rename" && (args["from"] != stage || args["to"] != "checkout-dir") {
						t.Errorf("rename request = %v", args)
					}
					if op == "/files:remove" && (args["path"] != stage || args["recursive"] != true) {
						t.Errorf("cleanup request = %v", args)
					}
				default:
					t.Errorf("unexpected workspace operation %s", op)
				}
				if op == failing {
					api.WriteProblem(w, api.ErrValidation("fixture workspace failure"))
					return
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			defer endpoint.Close()
			client := api.NewClient(endpoint.URL, "account-token")
			err := sandboxes.PublishCheckout(context.Background(), client, "example", "session-only", "checkout-dir", strings.NewReader("archive"))
			endpoint.Close()
			want := "/workspace:hydrate,/files:rename"
			if failing == "/workspace:hydrate" {
				want = "/workspace:hydrate"
			}
			if failing != "" {
				want += ",/files:remove"
			}
			if (err != nil) != (failing != "") || strings.Join(seen, ",") != want {
				t.Fatalf("publish returned %v with calls %v, want %q", err, seen, want)
			}
		})
	}
}

func TestCheckoutRefusesMismatchedPinnedCommit(t *testing.T) {
	f := newFixture(t)
	sb, code := f.create(t, pro(), `{"preset":"codex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	archive := checkoutTarball(t, "root/README.md")
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		return checkoutSource(archive), nil
	}
	f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error {
		t.Error("checkout published source from a different commit")
		return nil
	}
	var problem api.Problem
	body := `{"repository":"octocat/private","ref":"` + strings.Repeat("b", 40) + `"}`
	if code := f.call(t, f.h.Checkout, pro(), http.MethodPost, "", body, sb.ID, &problem); code < 400 || problem.Code != api.CodeSourceRefUnavailable {
		t.Fatalf("checkout = %d, %+v", code, problem)
	}
}

type checkoutProvenanceFault struct {
	sandboxes.WorkspaceCaptureStore
	failed bool
}

func (s *checkoutProvenanceFault) PutIdempotent(ctx context.Context, account, key string, status int, body []byte) error {
	if status == http.StatusOK && !s.failed {
		s.failed = true
		return context.DeadlineExceeded
	}
	return s.WorkspaceCaptureStore.PutIdempotent(ctx, account, key, status, body)
}

func TestCheckoutRetryRecoversPublishedDirectory(t *testing.T) {
	f := newFixture(t)
	sb, code := f.create(t, pro(), `{"preset":"claude-code"}`)
	if code != http.StatusCreated {
		t.Fatalf("create returned %d", code)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	f.h.WorkspaceCaptures = &checkoutProvenanceFault{WorkspaceCaptureStore: state.NewMemStore()}
	archive := checkoutTarball(t, "octocat-private-0123456/README.md")
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		return checkoutSource(archive), nil
	}
	published := []string{}
	f.h.PublishCheckout = func(_ context.Context, _, _, dir string, body io.Reader) error {
		published = append(published, dir)
		if _, err := io.Copy(io.Discard, body); err != nil {
			return err
		}
		// The guest completed the rename before the control plane lost its reply.
		return context.DeadlineExceeded
	}
	sandbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/files:stat") ||
			path.Base(r.URL.Query().Get("path")) != "octocat-private-0123456" {
			t.Errorf("unexpected recovery request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"dir"}`)
	}))
	defer sandbox.Close()
	f.h.JobClient = api.NewClient(sandbox.URL, "")
	call := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		request.SetPathValue("id", sb.ID)
		request.Header.Set("Idempotency-Key", "recover-checkout")
		writer := httptest.NewRecorder()
		f.h.Checkout(writer, request, pro())
		return writer
	}
	if first := call(checkoutRequest); first.Code != http.StatusServiceUnavailable {
		t.Fatalf("first checkout = %d %s", first.Code, first.Body)
	}
	retry := call(checkoutRequest)
	var receipt api.SandboxCheckout
	if retry.Code != http.StatusOK || len(published) != 1 || json.Unmarshal(retry.Body.Bytes(), &receipt) != nil ||
		receipt.Workdir != path.Join("/workspace", published[0], "octocat-private-0123456") || receipt.CommitSHA != checkoutSHA {
		t.Fatalf("retry = %d %s, published %v", retry.Code, retry.Body, published)
	}
	conflict := call(`{"repository":"octocat/private","ref":"main"}`)
	var problem api.Problem
	if err := json.Unmarshal(conflict.Body.Bytes(), &problem); err != nil || problem.Code != api.CodeIdempotencyKeyReused {
		t.Fatalf("changed keyed request = %d %s", conflict.Code, conflict.Body)
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestOperatorSessionRoundTripRequiresPrivateFile(t *testing.T) {
	path := t.TempDir() + "/operator-session.json"
	t.Setenv(operatorSessionFile, path)
	t.Setenv("FAAS_APID_URL", "https://api.gregale.test")
	want := operatorSession{
		BaseURL:   "https://api.gregale.test",
		Email:     "operator@gregale.test",
		AccountID: "account-1",
		Cookie:    "opaque-session",
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	if err := saveOperatorSession(want); err != nil {
		t.Fatalf("saveOperatorSession: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("session mode = %04o, want 0600", got)
	}
	got, err := loadOperatorSession()
	if err != nil {
		t.Fatalf("loadOperatorSession: %v", err)
	}
	if got.Cookie != want.Cookie || got.AccountID != want.AccountID {
		t.Fatalf("loaded session = %+v", got)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOperatorSession(); err == nil || !strings.Contains(err.Error(), "want 0600") {
		t.Fatalf("world-readable session load error = %v", err)
	}
}

func TestMutateComputeNodeViaAPIUsesSessionAndPollsIntent(t *testing.T) {
	const intentID = "11111111-1111-1111-1111-111111111111"
	var postSeen, pollSeen bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("faas_sid")
		if err != nil || cookie.Value != "opaque-session" {
			t.Errorf("session cookie = %v, %v", cookie, err)
		}
		if r.UserAgent() != operatorUserAgent {
			t.Errorf("User-Agent = %q", r.UserAgent())
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/admin/ops/nodes/node-a/drain":
			postSeen = true
			if r.Header.Get("Idempotency-Key") == "" {
				t.Error("missing Idempotency-Key")
			}
			if r.URL.Query().Get("confirm") != "true" || r.URL.Query().Get("reason") != "image_upgrade" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
			writeTestJSON(w, http.StatusAccepted, api.ObsNodeMutationResponse{
				OK: true, IntentID: intentID, StatusURL: "/v1/admin/operator-intents/" + intentID,
				RequestedLifecycle: "maintenance",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/admin/operator-intents/"+intentID:
			pollSeen = true
			writeTestJSON(w, http.StatusOK, api.OperatorIntentResponse{IntentID: intentID, Status: "succeeded"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()
	if code := mutateComputeNodeViaAPI("node-a", "drain", "image_upgrade", time.Second); code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
	}
	if !postSeen || !pollSeen {
		t.Fatalf("postSeen=%t pollSeen=%t", postSeen, pollSeen)
	}
	if !strings.Contains(out.String(), "status=succeeded") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestComputeNodeDrainStatusRequiresMaintenance(t *testing.T) {
	lifecycle := "draining"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, computeNodeDrainResponse{NodeName: "node-a", Lifecycle: lifecycle})
	}))
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()

	if code := computeNodeDrainStatusViaAPI("node-a"); code != 1 {
		t.Fatalf("draining exit = %d, stderr=%s", code, stderr.String())
	}
	lifecycle = "maintenance"
	out.Reset()
	if code := computeNodeDrainStatusViaAPI("node-a"); code != 0 {
		t.Fatalf("maintenance exit = %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(out.String(), "drain-safe") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestOperatorHTTPErrorExplainsStepUp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusForbidden, api.Problem{Status: http.StatusForbidden, Code: api.CodeStepUpRequired})
	}))
	defer server.Close()
	sess := operatorSession{BaseURL: server.URL, Cookie: "opaque-session"}
	err := newOperatorHTTPClient(&sess).doJSON(t.Context(), http.MethodPost, "/mutation", nil, nil, true, nil)
	if err == nil || !strings.Contains(err.Error(), "gregalectl auth step-up") {
		t.Fatalf("error = %v", err)
	}
}

// The platform flag list passed 1 MiB; a reply cut at the read limit must
// neither fail as bad JSON nor go unnoticed.
func TestOperatorHTTPReadsLargeReplies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int
		wantErr string
	}{
		{"past 1 MiB", 3 << 20, ""},
		{"past the limit", operatorResponseMaxBytes, "larger than 16 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeTestJSON(w, http.StatusOK, map[string]string{"value": strings.Repeat("x", tc.size)})
			}))
			defer server.Close()
			sess := operatorSession{BaseURL: server.URL, Cookie: "opaque-session"}
			var got struct {
				Value string `json:"value"`
			}
			err := newOperatorHTTPClient(&sess).doJSON(t.Context(), http.MethodGet, "/v1/admin/flags", nil, &got, false, nil)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got.Value) != tc.size {
				t.Fatalf("read %d bytes, error %v; want %d", len(got.Value), err, tc.size)
			}
		})
	}
}

// A new operator's session is mfa_pending but the account has no confirmed
// authenticator: /verify answers 409 mfa_required, and the CLI must send them
// to browser setup instead of echoing the raw problem.
func TestOperatorVerifyMFAPointsAnUnenrolledOperatorToSetup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/account/mfa/verify" {
			http.NotFound(w, r)
			return
		}
		if !strings.Contains(r.Header.Get("Cookie"), "opaque-session") {
			t.Errorf("verify sent no session cookie: %q", r.Header.Get("Cookie"))
		}
		writeTestJSON(w, http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: api.CodeMFARequired,
			Detail: "finish /v1/account/mfa/confirm before verifying or using recovery codes"})
	}))
	defer server.Close()
	sess := operatorSession{BaseURL: server.URL, Cookie: "opaque-session"}
	setup := server.URL + "/dashboard/account/mfa?action=enroll"
	err := newOperatorHTTPClient(&sess).verifyMFA(t.Context(), "123456")
	if err == nil || !strings.Contains(err.Error(), setup) {
		t.Fatalf("error = %v", err)
	}
	// An operator with no authenticator has no code to type.
	if err := newOperatorHTTPClient(&sess).verifyMFA(t.Context(), " "); err == nil || !strings.Contains(err.Error(), setup) {
		t.Fatalf("empty code error = %v", err)
	}
	if !sess.SteppedUpAt.IsZero() {
		t.Fatal("a refused verify must not stamp a step-up")
	}
}

// apid accepts each TOTP code once (RFC 6238 §5.2). Logging in spends the
// code; a forced step-up that reuses it must say the code was already used
// and keep the saved session, and the next code must step up and save the
// re-issued cookie. (Without --force a step-up this fresh asks nothing.)
func TestOperatorAuthLoginThenStepUpRefusesAReusedCode(t *testing.T) {
	const loginCode, nextCode = "123456", "654321"
	used := map[string]bool{}
	wantCookie, issued := "mfa-pending", 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/login":
			var req api.PasswordLoginRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email != "operator@gregale.test" || req.Password != "correct horse" {
				t.Errorf("login body = %+v, %v", req, err)
			}
			http.SetCookie(w, &http.Cookie{Name: "faas_sid", Value: wantCookie, MaxAge: 3600})
			writeTestJSON(w, http.StatusOK, api.PasswordLoginResponse{AccountID: "account-1", Plan: "pro"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/mfa/verify":
			if cookie, err := r.Cookie("faas_sid"); err != nil || cookie.Value != wantCookie {
				t.Errorf("verify session cookie = %v, %v; want %q", cookie, err, wantCookie)
			}
			var req api.MFAVerifyRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("verify body: %v", err)
			}
			if used[req.Totp] {
				writeTestJSON(w, http.StatusUnauthorized, api.Problem{Status: http.StatusUnauthorized, Code: api.CodeMFAInvalidCode, Detail: api.MFACodeReusedDetail})
				return
			}
			used[req.Totp] = true
			issued++
			wantCookie = fmt.Sprintf("stepped-up-%d", issued)
			http.SetCookie(w, &http.Cookie{Name: "faas_sid", Value: wantCookie, MaxAge: 3600})
			writeTestJSON(w, http.StatusOK, api.MFAVerifyResponse{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv(operatorSessionFile, t.TempDir()+"/operator-session.json")
	t.Setenv("FAAS_APID_URL", server.URL)
	t.Setenv(operatorSessionEnv, "")
	out, stderr, restore := captureOperatorIO()
	defer restore()

	answerOperatorPrompts(t, "correct horse", loginCode)
	if code := cmdOperatorAuthDispatch([]string{"login", "--email", "Operator@Gregale.test"}); code != 0 {
		t.Fatalf("login exit = %d, stderr=%s", code, stderr)
	}
	loggedIn, err := loadOperatorSession()
	if err != nil {
		t.Fatal(err)
	}
	if loggedIn.Cookie != "stepped-up-1" || loggedIn.AccountID != "account-1" || loggedIn.SteppedUpAt.IsZero() {
		t.Fatalf("session after login = %+v", loggedIn)
	}
	if !strings.Contains(out.String(), "operator session ready for operator@gregale.test") {
		t.Fatalf("login stdout = %q", out)
	}

	answerOperatorPrompts(t, loginCode)
	if code := cmdOperatorAuthDispatch([]string{"step-up", "--force"}); code != 1 {
		t.Fatalf("reused-code step-up exit = %d, want 1", code)
	}
	if want := "TOTP code rejected: " + api.MFACodeReusedDetail; !strings.Contains(stderr.String(), want) {
		t.Fatalf("reused-code stderr = %q, want %q", stderr, want)
	}
	if kept, err := loadOperatorSession(); err != nil || kept.Cookie != loggedIn.Cookie || !kept.SteppedUpAt.Equal(loggedIn.SteppedUpAt) {
		t.Fatalf("session after refused step-up = %+v, %v; want it unchanged", kept, err)
	}

	answerOperatorPrompts(t, nextCode)
	if code := cmdOperatorAuthDispatch([]string{"step-up", "--force"}); code != 0 {
		t.Fatalf("next-code step-up exit = %d, stderr=%s", code, stderr)
	}
	steppedUp, err := loadOperatorSession()
	if err != nil {
		t.Fatal(err)
	}
	if steppedUp.Cookie != "stepped-up-2" || steppedUp.SteppedUpAt.Before(loggedIn.SteppedUpAt) {
		t.Fatalf("session after step-up = %+v", steppedUp)
	}
}

// A step-up under a minute old is not repeated: the code on screen may be
// the one just spent. An older one, or --force, asks for a code.
func TestOperatorAuthStepUpSkipsAFreshStepUp(t *testing.T) {
	for _, tc := range []struct {
		name      string
		age       time.Duration
		args      []string
		wantAsked bool
	}{
		{"fresh", 10 * time.Second, nil, false},
		{"fresh with --force", 10 * time.Second, []string{"--force"}, true},
		{"older than a minute", 2 * time.Minute, nil, true},
		{"never stepped up", 0, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verified := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/account/mfa/verify" {
					t.Errorf("unexpected request %s", r.URL)
				}
				verified++
				http.SetCookie(w, &http.Cookie{Name: "faas_sid", Value: "stepped-up", MaxAge: 3600})
				writeTestJSON(w, http.StatusOK, api.MFAVerifyResponse{})
			}))
			defer server.Close()
			t.Setenv(operatorSessionFile, t.TempDir()+"/operator-session.json")
			t.Setenv("FAAS_APID_URL", server.URL)
			t.Setenv(operatorSessionEnv, "")
			sess := operatorSession{BaseURL: server.URL, Cookie: "opaque-session", ExpiresAt: time.Now().UTC().Add(time.Hour)}
			if tc.age > 0 {
				sess.SteppedUpAt = time.Now().UTC().Add(-tc.age)
			}
			if err := saveOperatorSession(sess); err != nil {
				t.Fatal(err)
			}
			out, stderr, restore := captureOperatorIO()
			defer restore()
			if tc.wantAsked {
				answerOperatorPrompts(t, "654321")
			} else {
				answerOperatorPrompts(t)
			}

			if code := cmdOperatorAuthDispatch(append([]string{"step-up"}, tc.args...)); code != 0 {
				t.Fatalf("exit = %d, stderr=%s", code, stderr)
			}
			if got := verified == 1; got != tc.wantAsked {
				t.Fatalf("verify requests = %d, want asked=%t", verified, tc.wantAsked)
			}
			skipped := strings.Contains(out.String(), "already valid until") && strings.Contains(out.String(), "--force")
			if skipped == tc.wantAsked {
				t.Fatalf("stdout = %q, want skipped=%t", out, !tc.wantAsked)
			}
		})
	}
}

// A FAAS_OPERATOR_SESSION cookie cannot be stepped up, so neither a
// step-up refusal from apid nor 'auth step-up' may send the operator to
// 'auth step-up'; both name the way out.
func TestOperatorEnvSessionStepUpNamesTheWayOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mutation" {
			t.Errorf("unexpected request %s", r.URL)
		}
		writeTestJSON(w, http.StatusForbidden, api.Problem{Status: http.StatusForbidden, Code: api.CodeStepUpRequired})
	}))
	defer server.Close()
	t.Setenv("FAAS_APID_URL", server.URL)
	t.Setenv(operatorSessionEnv, "env-cookie")
	sess, err := loadOperatorSession()
	if err != nil || !sess.fromEnv {
		t.Fatalf("loadOperatorSession = %+v, %v", sess, err)
	}
	err = newOperatorHTTPClient(&sess).doJSON(t.Context(), http.MethodPost, "/mutation", nil, nil, true, nil)
	if err == nil || !strings.Contains(err.Error(), "FAAS_OPERATOR_SESSION") || strings.Contains(err.Error(), "run 'gregalectl auth step-up'") {
		t.Fatalf("mutation error = %v", err)
	}

	_, stderr, restore := captureOperatorIO()
	defer restore()
	answerOperatorPrompts(t)
	if code := cmdOperatorAuthDispatch([]string{"step-up"}); code != 1 {
		t.Fatalf("step-up exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), envSessionStepUpHint) {
		t.Fatalf("step-up stderr = %q", stderr)
	}
}

// answerOperatorPrompts answers the next password and TOTP prompts in order.
func answerOperatorPrompts(t *testing.T, answers ...string) {
	t.Helper()
	old := readOperatorSecret
	t.Cleanup(func() { readOperatorSecret = old })
	readOperatorSecret = func(prompt string) (string, error) {
		if len(answers) == 0 {
			t.Fatalf("unexpected prompt %q", prompt)
		}
		answer := answers[0]
		answers = answers[1:]
		return answer, nil
	}
}

func installTestOperatorSession(t *testing.T, baseURL, cookie string) {
	t.Helper()
	path := t.TempDir() + "/operator-session.json"
	t.Setenv(operatorSessionFile, path)
	t.Setenv("FAAS_APID_URL", baseURL)
	t.Setenv(operatorSessionEnv, "")
	if err := saveOperatorSession(operatorSession{BaseURL: baseURL, Cookie: cookie, ExpiresAt: time.Now().UTC().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func captureOperatorIO() (*bytes.Buffer, *bytes.Buffer, func()) {
	out, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	oldOut, oldErr := osStdout, osStderr
	oldJSON := jsonOutput
	osStdout, osStderr = out, stderr
	jsonOutput = false
	return out, stderr, func() {
		osStdout, osStderr = oldOut, oldErr
		jsonOutput = oldJSON
	}
}

func writeTestJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

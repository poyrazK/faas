package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

// Regressions from the 2026-12-31 prod hunt that need the CLI's internals.

// r170: `run IMAGE -- cmd` ran a program called "--".
func TestRunImageDropsTheCommandSeparator(t *testing.T) {
	for _, args := range [][]string{{"alpine", "--", "ls", "-la"}, {"alpine", "ls", "-la"}, {"--image", "alpine", "--", "ls", "-la"}} {
		opts, ok := parseImageRunArgs(args)
		if !ok || opts.request.Image != "alpine" || opts.request.Args == nil || !reflect.DeepEqual(*opts.request.Args, []string{"ls", "-la"}) {
			t.Errorf("parse(%q) = %+v, %t", args, opts.request, ok)
		}
	}
	// Only the first separator is one; the command may use another.
	if opts, ok := parseImageRunArgs([]string{"alpine", "--", "env", "--", "x"}); !ok || !reflect.DeepEqual(*opts.request.Args, []string{"env", "--", "x"}) {
		t.Errorf("nested separator: %+v", opts.request.Args)
	}
}

// r174: `--delay -5m` printed the usage line without a reason.
func TestDelayedTaskNamesANegativeDelay(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--app", "demo", "--delay", "-5m"}, "-5m"},
		{[]string{"--app", "demo", "--delay", "5m"}, ""},
		{[]string{"--delay", "--app", "demo"}, ""},
		{[]string{"--app", "demo", "--delay"}, ""},
	} {
		if got, negative := negativeDelay(tc.args); got != tc.want || negative != (tc.want != "") {
			t.Errorf("negativeDelay(%q) = %q, %t", tc.args, got, negative)
		}
	}
}

// r177: a folder with only an index.html failed without saying what to add.
func TestStaticOnlySource(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if staticOnlySource(dir) {
		t.Fatal("an empty folder is not a static site")
	}
	write("index.html", "<h1>hi</h1>")
	if !staticOnlySource(dir) {
		t.Fatal("a folder with only index.html is a static site")
	}
	write("Dockerfile", "FROM nginx:alpine\n")
	if staticOnlySource(dir) {
		t.Fatal("a folder with a Dockerfile has a server")
	}
}

func huntServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	setupCLIRegression(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", testAPIKey('a'))
}

// r181: the first allowlist entry blocks every other destination, and the CLI
// said only "updated".
func TestEgressAllowlistSaysWhatIsBlocked(t *testing.T) {
	list := []string{}
	huntServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			var body struct {
				Allowlist []string `json:"egress_allowlist"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			list = body.Allowlist
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"slug": "demo", "egress_allowlist": list})
	})
	for _, step := range []struct {
		action, cidr, want string
	}{
		{"add", "1.1.1.1/32", "Every other destination is blocked"},
		{"add", "8.8.8.8/32", ""},
		{"remove", "8.8.8.8/32", ""},
		{"remove", "1.1.1.1/32", "can reach any destination again"},
	} {
		code, _, stderr := capturePreviewRun(t, []string{"app", "demo", "egress-allowlist", step.action, step.cidr})
		if code != 0 || !strings.Contains(stderr, step.want) || step.want == "" && strings.Contains(stderr, "destination") {
			t.Errorf("%s %s = %d, stderr %q, want %q", step.action, step.cidr, code, stderr, step.want)
		}
	}
}

// r162: the shared usage line opened with create's flags.
func TestAgentListNamesTheMissingOrg(t *testing.T) {
	huntServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, noun := range []string{"allowance", "remote"} {
		code, _, stderr := capturePreviewRun(t, []string{"agent", noun, "list"})
		if code != 1 || !strings.Contains(stderr, "gregale agent "+noun+" list needs --org SLUG") {
			t.Errorf("agent %s list = %d %q", noun, code, stderr)
		}
	}
}

// r172: session commands take the name given at create.
func TestSandboxSessionNameResolves(t *testing.T) {
	first, second := uuid.NewString(), uuid.NewString()
	items := []api.Sandbox{{ID: first, Name: "box"}, {ID: second, Name: "box-two"}}
	huntServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.SandboxList{Items: items})
	})
	resolve := func(args ...string) ([]string, int) { return resolveSandboxSessionName(args) }
	if got, code := resolve("pause", "box", "--no-wait"); code != 0 || !reflect.DeepEqual(got, []string{"pause", first, "--no-wait"}) {
		t.Errorf("name = %q, %d", got, code)
	}
	for _, args := range [][]string{{"pause", second}, {"pause", "unknown"}, {"list", "box"}, {"pause", "--no-wait"}} {
		if got, code := resolve(args...); code != 0 || !reflect.DeepEqual(got, args) {
			t.Errorf("%q became %q, %d", args, got, code)
		}
	}
	items = append(items, api.Sandbox{ID: uuid.NewString(), Name: "box"})
	if _, code := resolve("rm", "box"); code == 0 {
		t.Error("a name two sessions share was resolved")
	}
}

type fakeQueueBindingList []api.QueueBindingResponse

func (f fakeQueueBindingList) ListQueueBindings(context.Context, string) ([]api.QueueBindingResponse, error) {
	return f, nil
}

func (f fakeQueueBindingList) ListQueueBindingHistory(context.Context, string) ([]api.QueueBindingResponse, error) {
	return nil, nil
}

// r153: update and rm accepted only an ID, while every listing shows names.
func TestQueueBindingIDAcceptsAName(t *testing.T) {
	id := uuid.NewString()
	rows := fakeQueueBindingList{{ID: id, Name: "orders"}, {ID: uuid.NewString(), Name: "both"}, {ID: uuid.NewString(), Name: "both"}}
	for ref, want := range map[string]string{id: id, "orders": id, "both": "", "missing": ""} {
		got, err := queueBindingID(t.Context(), rows, "demo", ref)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("queueBindingID(%q) = %q, %v", ref, got, err)
		}
	}
}

// r191: a redirect to its own path loops.
func TestWarnRedirectLoop(t *testing.T) {
	for _, tc := range []struct {
		path, host, to string
		loops          bool
	}{
		{"/a", "", "/a", true},
		{"/a", "shop.example.com", "https://SHOP.example.com/a", true},
		{"/a", "shop.example.com", "https://other.example.com/a", false},
		{"/a", "", "/b", false},
		{"/*", "", "/a", false},
	} {
		action, _ := json.Marshal(map[string]any{"to": tc.to, "status_code": 302})
		stderr, restore := captureStderr(t)
		warnRedirectLoop(api.CreateEdgeRuleRequest{Kind: "redirect", MatchPath: tc.path, MatchHost: tc.host, Action: action})
		restore()
		if got := strings.Contains(stderr.String(), "loops"); got != tc.loops {
			t.Errorf("%s on %q to %s: warned %t", tc.path, tc.host, tc.to, got)
		}
	}
}

// r159: a binding that is still being set up was reported as missing, with
// advice to attach another.
func TestPostgresBindingNotReadyIsNotMissing(t *testing.T) {
	apps := []api.AppResponse{{ID: "app-1", Slug: "demo"}}
	bindings := []api.ManagedPostgresBinding{{AppID: "app-1", EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "provisioning"}}
	_, _, err := choosePostgresBinding(bindings, apps, "demo", "", "", []string{"read_write"})
	if err == nil || !strings.Contains(err.Error(), "is provisioning") {
		t.Fatalf("error = %v", err)
	}
	if hint := postgresBindingChoiceError(err, "db"); strings.Contains(hint.Error(), "postgres attach") {
		t.Fatalf("hint = %v", hint)
	}
}

// r192: a guessable alert secret passed without a word.
func TestWarnShortAlertSecret(t *testing.T) {
	for secret, want := range map[string]bool{"x": true, "": false, strings.Repeat("k", 32): false} {
		stderr, restore := captureStderr(t)
		warnShortAlertSecret(secret)
		restore()
		if got := strings.Contains(stderr.String(), "forge alerts"); got != want {
			t.Errorf("%d-character secret warned %t", len(secret), got)
		}
	}
}

// r165: storage without checksummed reads refused a parallel download and a
// restore instead of reading the object in one stream.
func TestBucketReadsFallBackWithoutChecksums(t *testing.T) {
	const key, body, tag = "file", "reviewed contents", `"reviewed"`
	bucket := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
			var request api.ObjectSignRequest
			_ = json.NewDecoder(r.Body).Decode(&request)
			if request.ChecksumMode != "" || request.VerifyMultipart || request.PartNumber != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "Unsupported", "no checksummed reads"))
				return
			}
			signed := api.ObjectSignedRequest{URL: "http://" + r.Host + "/read", Method: request.Method, ExpiresAt: time.Now().Add(time.Minute)}
			if request.IfMatch != "" {
				signed.Headers = map[string]string{"If-Match": request.IfMatch}
			}
			_ = json.NewEncoder(w).Encode(signed)
		case r.URL.Path == "/read":
			w.Header().Set("ETag", tag)
			_, _ = w.Write([]byte(body))
		case strings.HasSuffix(r.URL.Path, "/download-plan"):
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)

	file := filepath.Join(t.TempDir(), "copy")
	if code := run([]string{"bucket", "download", "demo", bucket, key, file, "--parallel", "2"}); code != 0 {
		t.Fatalf("parallel download = %d: %s", code, stderr)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != body || !strings.Contains(stderr.String(), "one stream") {
		t.Fatalf("download %q, %v, stderr %s", got, err, stderr)
	}

	destination := t.TempDir()
	planFile := filepath.Join(t.TempDir(), "restore.json")
	plan := bucketSyncPlan{App: "demo", Bucket: bucket, Directory: destination, Direction: "pull", Entries: []bucketSyncEntry{{
		Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: int64(len(body))},
	}}}
	if err := saveBucketSyncPlan(t.Context(), server.URL, planFile, &plan); err != nil {
		t.Fatal(err)
	}
	report := runBucketSyncPullReport(t, stdout, stderr, []string{"bucket", "sync", "apply", planFile, "--confirm", "--progress", "ndjson", "--json"}, 0)
	if len(report.Entries) != 1 || report.Entries[0].Status != "completed" {
		t.Fatalf("restore = %+v", report)
	}
	if got, err := os.ReadFile(filepath.Join(destination, key)); err != nil || string(got) != body {
		t.Fatalf("restored %q, %v", got, err)
	}
}

// r157: a script cut off by a lost connection said only "conn closed".
func TestPostgresScriptLostConnectionSaysWhatMayHaveRun(t *testing.T) {
	lost := errors.New("conn closed")
	if err := postgresSQLError(lost, postgresSQLOptions{write: true}); !errors.Is(err, lost) || !strings.Contains(err.Error(), "may have run") {
		t.Errorf("write = %v", err)
	}
	if err := postgresSQLError(lost, postgresSQLOptions{}); strings.Contains(err.Error(), "may have run") {
		t.Errorf("a read-only query cannot have changed anything: %v", err)
	}
	refused := &pgconn.PgError{Code: "23505", Message: "duplicate key"}
	if err := postgresSQLError(refused, postgresSQLOptions{write: true}); strings.Contains(err.Error(), "may have run") {
		t.Errorf("a refused statement is not a lost connection: %v", err)
	}
}

// r155: the binding is read with the runtime base's debug tools, and with the
// image's own printenv where the deployment's base predates them.
func TestReadAppTaskEnvFallsBackToTheImagesPrintenv(t *testing.T) {
	var commands [][]string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/apps/demo/tasks", func(w http.ResponseWriter, r *http.Request) {
		var request api.CreateAppTaskRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		commands = append(commands, request.Command)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.AppTaskResponse{ID: "t1", Status: api.AppTaskStatusQueued, Interactive: true,
			Attach: &api.AppTaskAttachInfo{Token: "tok", Path: api.AppTaskAttachPath("demo", "t1"), Subprotocol: api.AppTaskAttachSubprotocol}})
	})
	mux.HandleFunc("GET /v1/apps/demo/tasks/t1/attach", func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{Subprotocols: []string{api.AppTaskAttachSubprotocol}}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		exit := 126
		terminal := api.AppTaskAttachTerminalMessage{Status: api.AppTaskStatusFailed, ExitCode: &exit,
			Failure: &api.AppTaskFailure{Code: "debug_tools_unavailable", Message: "no debug tools"}}
		if len(commands) == 2 {
			_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{api.AppTaskAttachStdout}, "postgres://db\n"...))
			exit = 0
			terminal.Status, terminal.Failure = api.AppTaskStatusSucceeded, nil
		}
		raw, err := api.EncodeAppTaskAttachTerminal(terminal)
		if err != nil {
			t.Error(err)
		}
		_ = conn.WriteMessage(websocket.BinaryMessage, raw)
		_, _, _ = conn.ReadMessage()
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	value, err := readAppTaskEnv(t.Context(), api.NewClient(server.URL, "token"), "demo", "DATABASE_URL", 10*time.Second)
	if err != nil || value != "postgres://db" {
		t.Fatalf("value %q, %v", value, err)
	}
	if want := [][]string{{api.AppTaskDebugCommand, "printenv", "DATABASE_URL"}, {"printenv", "DATABASE_URL"}}; !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands %q, want %q", commands, want)
	}
}

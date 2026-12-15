package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// keylessSwitchServer fakes two apps: api holds a keyed, a keyless and a
// revoked binding on one bucket; worker holds one keyed binding. Converting
// binding-bad is refused.
func keylessSwitchServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	converted := []string{}
	binding := func(id, bucket string, keyless bool, status string) string {
		return `{"id":"` + id + `","bucket_id":"` + bucket + `","scope":"production","prefix":"P_` + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + `","credential":{"id":"c-` + id + `","bucket_id":"` + bucket + `","access_key_id":"AKIA_SECRET_SENTINEL","permission":"read_write","status":"` + status + `"},"secret_keys":{},"keyless":` + map[bool]string{true: "true", false: "false"}[keyless] + `}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/capabilities":
			_, _ = w.Write([]byte(`{"hidden_capabilities":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps":
			_, _ = w.Write([]byte(`[{"id":"a1","slug":"api"},{"id":"a2","slug":"worker"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/api/buckets":
			_, _ = w.Write([]byte(`{"items":[{"id":"bucket-1","name":"assets","scope":"production","state":"ready"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/worker/buckets":
			_, _ = w.Write([]byte(`{"items":[{"id":"bucket-2","name":"jobs","scope":"production","state":"ready"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/api/buckets/bucket-1/compute-bindings":
			_, _ = w.Write([]byte(`{"items":[` + binding("binding-1", "bucket-1", false, "active") + `,` + binding("binding-bad", "bucket-1", false, "active") + `,` + binding("binding-2", "bucket-1", true, "active") + `,` + binding("binding-old", "bucket-1", false, "revoked") + `]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/worker/buckets/bucket-2/compute-bindings":
			_, _ = w.Write([]byte(`{"items":[` + binding("binding-3", "bucket-2", false, "active") + `]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keyless"):
			parts := strings.Split(r.URL.Path, "/")
			id := parts[len(parts)-2]
			mu.Lock()
			converted = append(converted, id)
			mu.Unlock()
			if id == "binding-bad" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Binding is busy","status":409,"code":"conflict"}`))
				return
			}
			_, _ = w.Write([]byte(binding(id, parts[5], true, "active")))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), converted...)
	}
}

func captureKeylessSwitchOutput(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previousOut, previousJSON := (*main.OsStdout), (*main.JsonOutput)
	(*main.OsStdout), (*main.JsonOutput) = &out, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = previousOut, previousJSON })
	return &out
}

// ADR-20261208152756 amendment 2: audit lists active stored-key bindings
// across every app, leaving out keyless and revoked ones.
func TestCmdBindingsObjectStorageAuditListsStoredKeyBindingsAcrossApps(t *testing.T) {
	keylessSwitchServer(t)
	out := captureKeylessSwitchOutput(t)
	if code := main.Run([]string{"--json", "bindings", "object-storage", "audit"}); code != 0 {
		t.Fatalf("exit = %d, output = %s", code, out.String())
	}
	var got struct {
		Items []struct {
			App, ID, Bucket string
		} `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	ids := []string{}
	for _, item := range got.Items {
		ids = append(ids, item.App+"/"+item.Bucket+"/"+item.ID)
	}
	if strings.Join(ids, ",") != "api/assets/binding-1,api/assets/binding-bad,worker/jobs/binding-3" {
		t.Fatalf("keyed bindings = %v", ids)
	}
	if strings.Contains(out.String(), "AKIA_SECRET_SENTINEL") {
		t.Fatalf("output exposed the access key id: %s", out.String())
	}
}

// ADR-20261208152756 amendment 2: --all switches each stored-key binding of
// one app, carries on past a refusal and exits 1 when one did not switch.
func TestCmdBindingsObjectStorageKeylessAllSwitchesEachBindingOfOneApp(t *testing.T) {
	_, converted := keylessSwitchServer(t)
	out := captureKeylessSwitchOutput(t)
	code := main.Run([]string{"--json", "bindings", "object-storage", "keyless", "api", "--all", "--yes"})
	if code != 1 {
		t.Fatalf("exit = %d, want 1 for the refused binding; output = %s", code, out.String())
	}
	if got := strings.Join(converted(), ","); got != "binding-1,binding-bad" {
		t.Fatalf("converted = %s, want only api's stored-key bindings", got)
	}
	var got struct {
		App   string `json:"app"`
		Items []struct {
			ID, Result, Error string
			Keyless           bool
		} `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	if got.App != "api" || len(got.Items) != 2 || got.Items[0].Result != "switched" || !got.Items[0].Keyless ||
		got.Items[1].Result != "failed" || got.Items[1].Error == "" {
		t.Fatalf("results = %+v", got)
	}
}

// --all changes several bindings, so a caller who cannot answer a prompt
// must pass --yes.
func TestCmdBindingsObjectStorageKeylessAllNeedsConfirmation(t *testing.T) {
	_, converted := keylessSwitchServer(t)
	out := captureKeylessSwitchOutput(t)
	if code := main.Run([]string{"--json", "bindings", "object-storage", "keyless", "api", "--all"}); code == 0 {
		t.Fatalf("switched without confirmation; output = %s", out.String())
	}
	if len(converted()) != 0 {
		t.Fatalf("converted %v without confirmation", converted())
	}
}

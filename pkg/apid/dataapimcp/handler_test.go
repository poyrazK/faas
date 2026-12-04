package dataapimcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/state"
	keystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

var (
	testAcct = state.Account{ID: "acct-1"}
	testApp  = state.App{ID: "app-1", Slug: "notes-data"}
	testKey  = "gdsk_" + strings.Repeat("K", 43)
)

type seen struct {
	method, path, query string
	header              http.Header
	body                string
}

// fixture returns a handler whose app is an httptest server answering with
// respond, and the requests that server saw.
func fixture(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (dataapimcp.Handler, *[]seen) {
	t.Helper()
	var requests []seen
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, seen{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), string(body)})
		respond(w, r)
	}))
	t.Cleanup(app.Close)
	h := dataapimcp.Handler{
		Store: keystore.NewMem(),
		// The test seal keeps the namespace beside the key, as age does.
		Seal: func(namespace string, key []byte) ([]byte, error) { return append([]byte(namespace+"|"), key...), nil },
		Open: func(_ context.Context, sealed []byte) (string, []byte, error) {
			namespace, key, ok := bytes.Cut(sealed, []byte("|"))
			if !ok {
				return "", nil, errors.New("not sealed")
			}
			return string(namespace), key, nil
		},
		Client: app.Client(),
		AppURL: func(string) string { return app.URL },
	}
	return h, &requests
}

func call(t *testing.T, serve func(http.ResponseWriter, *http.Request), method string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	w := httptest.NewRecorder()
	serve(w, httptest.NewRequest(method, "/", reader))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func enable(t *testing.T, h dataapimcp.Handler, req api.DataAPIMCPSettingsRequest) {
	t.Helper()
	w, _ := call(t, func(w http.ResponseWriter, r *http.Request) { h.Enable(w, r, testAcct, testApp) }, http.MethodPut, req)
	if w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
}

func request(h dataapimcp.Handler, route string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) { h.Request(w, r, testAcct, testApp, route) }
}

func TestDataAPIMCPRefusesUntilTheOwnerTurnsItOn(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "notes"})
	if w.Code != http.StatusConflict || out["code"] != api.CodeDataAPIMCPDisabled || !strings.Contains(out["hint"].(string), "--mcp on") {
		t.Fatalf("disabled answer = %d %v", w.Code, out)
	}
	if len(*requests) != 0 {
		t.Fatal("a disabled Data API was called")
	}
	w, out = call(t, func(w http.ResponseWriter, r *http.Request) { h.Settings(w, r, testAcct, testApp) }, http.MethodGet, nil)
	if w.Code != http.StatusOK || out["enabled"] != false {
		t.Fatalf("settings = %d %v", w.Code, out)
	}
}

func TestDataAPIMCPSelectSendsTheHeldKeyAsTheSubject(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "0-0/*")
		_, _ = w.Write([]byte(`[{"id":1}]`))
	})
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey, Subject: "agent-7"})
	w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Schema: "api", Relation: "notes", Query: "select=id&done=eq.false"})
	if w.Code != http.StatusOK || out["status"] != float64(200) || out["app"] != "notes-data" || out["content_range"] != "0-0/*" {
		t.Fatalf("select = %d %v", w.Code, out)
	}
	if rows, _ := json.Marshal(out["body"]); string(rows) != `[{"id":1}]` {
		t.Fatalf("rows = %s", rows)
	}
	got := (*requests)[0]
	if got.method != http.MethodGet || got.path != "/rest/v1/notes" || got.query != "done=eq.false&limit=100&select=id" {
		t.Fatalf("Data API saw %s %s?%s", got.method, got.path, got.query)
	}
	if got.header.Get("Authorization") != "Bearer "+testKey || got.header.Get("X-Gregale-Subject") != "agent-7" || got.header.Get("Accept-Profile") != "api" {
		t.Fatalf("headers = %v", got.header)
	}
	// The key never reaches the response or the settings.
	_, settings := call(t, func(w http.ResponseWriter, r *http.Request) { h.Settings(w, r, testAcct, testApp) }, http.MethodGet, nil)
	if raw, _ := json.Marshal([]any{out, settings}); strings.Contains(string(raw), testKey) || settings["subject"] != "agent-7" || settings["enabled"] != true {
		t.Fatalf("settings or result leaked the key or lost the subject: %s", raw)
	}
}

func TestDataAPIMCPWritesAskForRepresentationAndHonourReadOnly(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`[{"id":2}]`))
	})
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	insert := api.DataAPIMCPRequest{Operation: api.DataAPIMCPInsert, Relation: "notes", Body: json.RawMessage(`{"title":"x"}`), Upsert: true}
	if w, out := call(t, request(h, "write"), http.MethodPost, insert); w.Code != http.StatusOK || out["status"] != float64(201) {
		t.Fatalf("insert = %d %v", w.Code, out)
	}
	got := (*requests)[0]
	if got.method != http.MethodPost || got.body != `{"title":"x"}` || got.header.Get("Prefer") != "return=representation,resolution=merge-duplicates" || got.header.Get("X-Gregale-Subject") != "" {
		t.Fatalf("insert reached the Data API as %s %q %v", got.method, got.body, got.header)
	}
	// An operation on the wrong route is refused before any call.
	if w, _ := call(t, request(h, "read"), http.MethodPost, insert); w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("insert on the read route = %d", w.Code)
	}
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey, ReadOnly: true})
	w, out := call(t, request(h, "delete"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPDelete, Relation: "notes", Query: "id=eq.2"})
	if w.Code != http.StatusForbidden || out["code"] != api.CodeDataAPIMCPReadOnly {
		t.Fatalf("read-only delete = %d %v", w.Code, out)
	}
	if len(*requests) != 1 {
		t.Fatalf("Data API called %d times", len(*requests))
	}
}

func TestDataAPIMCPSignFileIsAuditedOnTheReadRoute(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"url":"https://s3.example/x?X-Amz-Expires=604800","expires_at":"2026-12-11T00:00:00Z"}`))
	})
	// Read-only keys may sign too: a link is a read of the file.
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey, ReadOnly: true})
	var audits []map[string]any
	var kinds []string
	h.Audit = func(_ context.Context, kind, _ string, data map[string]any) {
		kinds, audits = append(kinds, kind), append(audits, data)
	}
	sign := api.DataAPIMCPRequest{Operation: api.DataAPIMCPSignFile, Bucket: "uploads", File: "alice/q4 report.pdf", Body: json.RawMessage(`{"expires_in":604800}`)}
	if w, out := call(t, request(h, "read"), http.MethodPost, sign); w.Code != http.StatusOK || out["status"] != float64(200) {
		t.Fatalf("sign = %d %v", w.Code, out)
	}
	got := (*requests)[0]
	if got.method != http.MethodPost || got.path != "/storage/v1/sign/uploads/alice/q4 report.pdf" || got.body != `{"expires_in":604800}` || got.header.Get("Content-Type") != "application/json" {
		t.Fatalf("Data API saw %s %s %q %v", got.method, got.path, got.body, got.header)
	}
	if len(kinds) != 1 || kinds[0] != "data_api.mcp_sign_file" || audits[0]["bucket"] != "uploads" || audits[0]["file"] != "alice/q4 report.pdf" {
		t.Fatalf("audits = %v %v", kinds, audits)
	}
	if options, _ := json.Marshal(audits[0]["options"]); string(options) != `{"expires_in":604800}` {
		t.Fatalf("audited options = %s", options)
	}
	// Other reads stay unaudited.
	if w, _ := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "notes"}); w.Code != http.StatusOK || len(kinds) != 1 {
		t.Fatalf("select = %d, audits %v", w.Code, kinds)
	}
}

func TestDataAPIMCPBoundsRowsAndAnswers(t *testing.T) {
	big := strings.Repeat("x", api.DataAPIMCPResponseMaxBytes)
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`"` + big + `"`)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	if w, _ := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "notes", Query: "limit=5000"}); w.Code == http.StatusOK || len(*requests) != 0 {
		t.Fatalf("limit above the cap = %d after %d calls", w.Code, len(*requests))
	}
	w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "notes", Query: "limit=10"})
	if w.Code != http.StatusUnprocessableEntity || out["code"] != api.CodeDataAPIMCPResponseLarge {
		t.Fatalf("large answer = %d %v", w.Code, out)
	}
}

func TestDataAPIMCPRefusesAKeySealedForAnotherApp(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	if err := h.Store.Put(context.Background(), testAcct.ID, testApp.ID, keystore.Key{Sealed: []byte(dataapimcp.Namespace("app-2") + "|" + testKey)}); err != nil {
		t.Fatal(err)
	}
	w, _ := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSchema})
	if w.Code != http.StatusServiceUnavailable || len(*requests) != 0 {
		t.Fatalf("swapped key = %d after %d calls", w.Code, len(*requests))
	}
}

func TestDataAPIMCPDisableForgetsTheKey(t *testing.T) {
	h, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	if w, _ := call(t, func(w http.ResponseWriter, r *http.Request) { h.Disable(w, r, testAcct, testApp) }, http.MethodDelete, nil); w.Code != http.StatusNoContent {
		t.Fatalf("disable = %d", w.Code)
	}
	if _, err := h.Store.Get(context.Background(), testAcct.ID, testApp.ID); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatalf("key kept after disable: %v", err)
	}
}

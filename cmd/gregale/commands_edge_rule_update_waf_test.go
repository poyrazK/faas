package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `edge rule update --kind waf` with some WAF flags keeps the stored
// action's other settings: --waf-mode alone used to rebuild the action from
// defaults and drop the rule's excluded rule IDs and GraphQL paths.
func TestEdgeRuleUpdateWAFKeepsStoredSettings(t *testing.T) {
	stored := `{"mode":"observe","paranoia_level":1,"anomaly_threshold":7,"exclude_rule_ids":[942100],"graphql_paths":["/query"]}`
	for _, tc := range []struct {
		name string
		args []string
		want api.EdgeRuleWAFAction
	}{
		{name: "mode only", args: []string{"--waf-mode", "block"},
			want: api.EdgeRuleWAFAction{Mode: "block", ParanoiaLevel: 1, AnomalyThreshold: 7, InspectBodyBytes: api.EdgeWAFDefaultInspectBodyBytes, ExcludeRuleIDs: []int{942100}, GraphQLPaths: []string{"/query"}}},
		{name: "replace a list", args: []string{"--waf-exclude-rules", "920350,941160"},
			want: api.EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 1, AnomalyThreshold: 7, InspectBodyBytes: api.EdgeWAFDefaultInspectBodyBytes, ExcludeRuleIDs: []int{920350, 941160}, GraphQLPaths: []string{"/query"}}},
		{name: "clear a list", args: []string{"--waf-graphql-paths", ""},
			want: api.EdgeRuleWAFAction{Mode: "observe", ParanoiaLevel: 1, AnomalyThreshold: 7, InspectBodyBytes: api.EdgeWAFDefaultInspectBodyBytes, ExcludeRuleIDs: []int{942100}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu   sync.Mutex
				sent json.RawMessage
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/rule-1"):
					_, _ = w.Write([]byte(`{"id":"rule-1","kind":"waf","action":` + stored + `}`))
				case r.Method == http.MethodPatch:
					body, _ := io.ReadAll(r.Body)
					var req struct {
						Action json.RawMessage `json:"action"`
					}
					_ = json.Unmarshal(body, &req)
					mu.Lock()
					sent = req.Action
					mu.Unlock()
					_, _ = w.Write([]byte(`{"id":"rule-1","kind":"waf"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			_, stderr, restore := main.SwapIO(t)
			defer restore()
			args := append([]string{"edge", "rule", "update", "rule-1", "--kind", "waf"}, tc.args...)
			if code := main.Run(args); code != 0 {
				t.Fatalf("update exit = %d: %s", code, stderr())
			}
			mu.Lock()
			defer mu.Unlock()
			var got api.EdgeRuleWAFAction
			if err := json.Unmarshal(sent, &got); err != nil {
				t.Fatalf("PATCH action %s: %v", sent, err)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(tc.want)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("PATCH action = %s, want %s", gotJSON, wantJSON)
			}
		})
	}
}

// The merge keeps a stored field this CLI does not know (a newer apid's),
// and says how to move a paranoia-level-2 rule to block.
func TestMergeEdgeRuleWAFAction(t *testing.T) {
	stored := json.RawMessage(`{"mode":"observe","paranoia_level":1,"future_field":true}`)
	got, err := main.MergeEdgeRuleWAFAction(stored, "block", map[string]bool{"waf-mode": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"future_field":true`) || !strings.Contains(string(got), `"mode":"block"`) {
		t.Errorf("merged = %s, want mode block and future_field kept", got)
	}
	_, err = main.MergeEdgeRuleWAFAction(json.RawMessage(`{"mode":"observe","paranoia_level":2}`), "block", map[string]bool{"waf-mode": true})
	if err == nil || !strings.Contains(err.Error(), "--waf-paranoia-level 1") {
		t.Errorf("block on a level-2 rule: err = %v, want a --waf-paranoia-level 1 hint", err)
	}
}

// --kind waf on a rule of another kind is refused before any PATCH.
func TestEdgeRuleUpdateWAFRefusesOtherKind(t *testing.T) {
	var patched atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"rule-1","kind":"throttle","action":{}}`))
		case http.MethodPatch:
			patched.Store(true)
			_, _ = w.Write([]byte(`{"id":"rule-1"}`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	_, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"edge", "rule", "update", "rule-1", "--kind", "waf", "--waf-mode", "block"}); code == 0 || patched.Load() {
		t.Fatalf("update of a throttle rule with --kind waf: exit %d, patched %v; want a refusal before the PATCH", code, patched.Load())
	}
}

// The merge PATCH carries If-Match with the ETag the rule was read with.
// When the rules changed in between (a dashboard Exclude), the CLI re-reads
// the rule and merges again, keeping that change.
func TestEdgeRuleUpdateWAFRetriesOnConcurrentChange(t *testing.T) {
	var (
		mu       sync.Mutex
		gets     int
		ifMatch  []string
		lastSent json.RawMessage
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			gets++
			if gets == 1 {
				w.Header().Set("ETag", `"v1"`)
				_, _ = w.Write([]byte(`{"id":"rule-1","kind":"waf","action":{"mode":"observe","paranoia_level":1}}`))
				return
			}
			// An Exclude landed between the first read and the PATCH.
			w.Header().Set("ETag", `"v2"`)
			_, _ = w.Write([]byte(`{"id":"rule-1","kind":"waf","action":{"mode":"observe","paranoia_level":1,"exclude_rule_ids":[942100]}}`))
		case http.MethodPatch:
			ifMatch = append(ifMatch, r.Header.Get("If-Match"))
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Action json.RawMessage `json:"action"`
			}
			_ = json.Unmarshal(body, &req)
			lastSent = req.Action
			if r.Header.Get("If-Match") != `"v2"` {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Edge rules changed","status":412,"code":"edge_rules_version_mismatch"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"rule-1","kind":"waf"}`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"edge", "rule", "update", "rule-1", "--kind", "waf", "--waf-mode", "block"}); code != 0 {
		t.Fatalf("update exit = %d: %s", code, stderr())
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{`"v1"`, `"v2"`}; strings.Join(ifMatch, " ") != strings.Join(want, " ") {
		t.Errorf("If-Match sent = %q, want %q", ifMatch, want)
	}
	if !strings.Contains(string(lastSent), `"exclude_rule_ids":[942100]`) || !strings.Contains(string(lastSent), `"mode":"block"`) {
		t.Errorf("final action = %s, want mode block with the concurrent exclusion kept", lastSent)
	}
}

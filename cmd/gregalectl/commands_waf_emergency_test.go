package main

// adr: 20261202210153 — gregalectl waf-emergency edits the rule set with the
// version it read and refuses a set the gateways could not compile.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const testWAFEmergencyRule = `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1,t:none,t:lowercase"`

func wafEmergencyEntry(t *testing.T, version int64, rules ...api.EdgeWAFEmergencyRule) api.OperatorRuntimeConfig {
	t.Helper()
	if rules == nil {
		rules = []api.EdgeWAFEmergencyRule{}
	}
	raw, err := json.Marshal(api.EdgeWAFEmergencyRuleSet{Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	return api.OperatorRuntimeConfig{Key: api.EdgeWAFEmergencyRulesKey, Kind: "edge_waf_emergency_rules", ApplyMode: "hot", Mutable: true,
		DefaultValue: json.RawMessage(`{"rules":[]}`), DesiredValue: raw, EffectiveValue: raw, Version: version, Status: "applied"}
}

// wafEmergencyServer serves the config catalog and captures a write; writes
// is how many PATCHes it saw.
func wafEmergencyServer(t *testing.T, entry api.OperatorRuntimeConfig, captured *operatorConfigPatchRequest, writes *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/admin/config":
			writeTestJSON(w, http.StatusOK, operatorConfigListResponse{Items: []api.OperatorRuntimeConfig{entry}})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/admin/config/"+api.EdgeWAFEmergencyRulesKey:
			*writes++
			assertConfigMutationHeaders(t, r)
			if err := json.NewDecoder(r.Body).Decode(captured); err != nil {
				t.Fatalf("decode patch: %v", err)
			}
			writeTestJSON(w, http.StatusOK, api.OperatorRuntimeConfig{Key: api.EdgeWAFEmergencyRulesKey, Version: entry.Version + 1, Status: "pending", EffectiveValue: captured.Value})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func runWAFEmergencyCommand(t *testing.T, serverURL string, args ...string) (int, string, string) {
	t.Helper()
	installTestOperatorSession(t, serverURL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()
	code := cmdWAFEmergencyDispatch(args)
	return code, out.String(), stderr.String()
}

func writeWAFEmergencyRuleFile(t *testing.T, rule string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rule.conf")
	if err := os.WriteFile(path, []byte(rule+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWAFEmergencyCommands(t *testing.T) {
	confirm := []string{"--reason", "CVE-2021-44228 virtual patch", "--trace-id", testConfigTraceID, "--yes"}
	existing := api.EdgeWAFEmergencyRule{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: api.EdgeWAFEmergencyModeObserve, Rule: testWAFEmergencyRule}
	good := writeWAFEmergencyRuleFile(t, testWAFEmergencyRule)
	deny := writeWAFEmergencyRuleFile(t, `SecRule ARGS "@rx x" "id:10001,phase:1,deny"`)
	addArgs := func(file string, extra ...string) []string {
		return append(append([]string{"add", "--id", "GM-0001", "--title", "Log4Shell lookup", "--reference", "CVE-2021-44228", "--rule-file", file}, extra...), confirm...)
	}
	lib4 := libraryRule(t, "GM-0004")
	lib4Block, lib4Old := lib4, lib4
	lib4Block.Mode = api.EdgeWAFEmergencyModeBlock
	lib4Old.Title, lib4Old.Rule = "older copy", `SecRule REQUEST_HEADERS:x-middleware-subrequest "@rx ." "id:10004,phase:1,t:none"`
	lib4OldBlock := lib4Old
	lib4OldBlock.Mode = api.EdgeWAFEmergencyModeBlock

	for _, tc := range []struct {
		name      string
		existing  []api.EdgeWAFEmergencyRule
		args      []string
		wantCode  int
		wantRules []api.EdgeWAFEmergencyRule // nil: no write
		wantErr   string
	}{
		{name: "add", args: addArgs(good), wantRules: []api.EdgeWAFEmergencyRule{existing}},
		{name: "add block", args: addArgs(good, "--mode", "block"),
			wantRules: []api.EdgeWAFEmergencyRule{{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: "block", Rule: testWAFEmergencyRule}}},
		{name: "add refuses a rule gateways would refuse", args: addArgs(deny), wantCode: 2, wantErr: `action "deny" is not allowed`},
		{name: "add refuses an existing id", existing: []api.EdgeWAFEmergencyRule{existing}, args: addArgs(good), wantCode: 2, wantErr: "--replace"},
		{name: "add needs --yes", args: []string{"add", "--id", "GM-0001", "--title", "t", "--reference", "r", "--rule-file", good, "--reason", "why not"}, wantCode: 2, wantErr: "--yes"},
		{name: "mode block", existing: []api.EdgeWAFEmergencyRule{existing}, args: append([]string{"mode", "--id", "GM-0001", "--mode", "block"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: "block", Rule: testWAFEmergencyRule}}},
		{name: "mode refuses an unknown mode", existing: []api.EdgeWAFEmergencyRule{existing}, args: append([]string{"mode", "--id", "GM-0001", "--mode", "warn"}, confirm...), wantCode: 2, wantErr: "mode must be"},
		{name: "remove", existing: []api.EdgeWAFEmergencyRule{existing}, args: append([]string{"remove", "--id", "GM-0001"}, confirm...), wantRules: []api.EdgeWAFEmergencyRule{}},
		{name: "remove an unknown rule", args: append([]string{"remove", "--id", "GM-0002"}, confirm...), wantCode: 2, wantErr: `no rule "GM-0002"`},
		{name: "add from library", existing: []api.EdgeWAFEmergencyRule{existing}, args: append([]string{"add", "--from-library", "GM-0004"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{existing, lib4}},
		{name: "add from library in block", args: append([]string{"add", "--from-library", "GM-0004", "--id", "GM-0004", "--mode", "block"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{lib4Block}},
		{name: "add from library replaces an older copy", existing: []api.EdgeWAFEmergencyRule{lib4Old}, args: append([]string{"add", "--from-library", "GM-0004", "--replace"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{lib4}, wantErr: "was: " + lib4Old.Rule},
		{name: "replace keeps a blocking rule in block", existing: []api.EdgeWAFEmergencyRule{lib4OldBlock}, args: append([]string{"add", "--from-library", "GM-0004", "--replace"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{lib4Block}, wantErr: "replacing GM-0004's rule (mode block)"},
		{name: "replace with an explicit mode sets it", existing: []api.EdgeWAFEmergencyRule{lib4OldBlock}, args: append([]string{"add", "--from-library", "GM-0004", "--replace", "--mode", "observe"}, confirm...),
			wantRules: []api.EdgeWAFEmergencyRule{lib4}},
		{name: "add from library refuses an existing id", existing: []api.EdgeWAFEmergencyRule{lib4Old}, args: append([]string{"add", "--from-library", "GM-0004"}, confirm...), wantCode: 2, wantErr: "--replace"},
		{name: "add from library refuses a rule file", args: append([]string{"add", "--from-library", "GM-0004", "--rule-file", good}, confirm...), wantCode: 2, wantErr: "drop --title, --reference and --rule-file"},
		{name: "add from library refuses another id", args: append([]string{"add", "--from-library", "GM-0004", "--id", "GM-0001"}, confirm...), wantCode: 2, wantErr: "does not match"},
		{name: "add from library refuses an unknown id", args: append([]string{"add", "--from-library", "GM-0999"}, confirm...), wantCode: 2, wantErr: `no library rule "GM-0999"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured operatorConfigPatchRequest
			writes := 0
			server := wafEmergencyServer(t, wafEmergencyEntry(t, 3, tc.existing...), &captured, &writes)
			defer server.Close()
			code, out, stderr := runWAFEmergencyCommand(t, server.URL, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d; stderr=%s", code, tc.wantCode, stderr)
			}
			if tc.wantErr != "" && !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want %q", stderr, tc.wantErr)
			}
			if tc.wantRules == nil {
				if writes != 0 {
					t.Fatalf("wrote %d times, want none", writes)
				}
				return
			}
			if writes != 1 || captured.ExpectedVersion == nil || *captured.ExpectedVersion != 3 || captured.Reason != "CVE-2021-44228 virtual patch" {
				t.Fatalf("writes=%d request=%+v, want one write at version 3", writes, captured)
			}
			got, err := api.ParseEdgeWAFEmergencyRuleSet(captured.Value)
			if err != nil {
				t.Fatalf("written value: %v (%s)", err, captured.Value)
			}
			if !wafEmergencyRulesEqual(got.Rules, tc.wantRules) {
				t.Errorf("rules = %+v, want %+v", got.Rules, tc.wantRules)
			}
			if !strings.Contains(out, "version=4") || !strings.Contains(out, "trace_id="+testConfigTraceID) {
				t.Errorf("stdout = %q", out)
			}
		})
	}
}

func wafEmergencyRulesEqual(a, b []api.EdgeWAFEmergencyRule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWAFEmergencyListJSON(t *testing.T) {
	var captured operatorConfigPatchRequest
	writes := 0
	entry := wafEmergencyEntry(t, 7, api.EdgeWAFEmergencyRule{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: "block", Rule: testWAFEmergencyRule})
	server := wafEmergencyServer(t, entry, &captured, &writes)
	defer server.Close()
	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()
	jsonOutput = true
	if code := cmdWAFEmergencyDispatch([]string{"list"}); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr)
	}
	var got struct {
		Rules   []api.EdgeWAFEmergencyRule `json:"rules"`
		Version int64                      `json:"version"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Version != 7 || len(got.Rules) != 1 || got.Rules[0].Mode != "block" {
		t.Fatalf("json = %q (%v)", out.String(), err)
	}
}

func TestWAFEmergencyListAndCheck(t *testing.T) {
	var captured operatorConfigPatchRequest
	writes := 0
	entry := wafEmergencyEntry(t, 7, api.EdgeWAFEmergencyRule{ID: "GM-0001", Title: "Log4Shell lookup", Reference: "CVE-2021-44228", Mode: "block", Rule: testWAFEmergencyRule})
	server := wafEmergencyServer(t, entry, &captured, &writes)
	defer server.Close()
	code, out, stderr := runWAFEmergencyCommand(t, server.URL, "list")
	if code != 0 || !strings.Contains(out, "version=7") || !strings.Contains(out, "GM-0001") || !strings.Contains(out, "CVE-2021-44228") {
		t.Fatalf("list exit=%d out=%q stderr=%q", code, out, stderr)
	}

	good := writeWAFEmergencyRuleFile(t, testWAFEmergencyRule)
	if code, out, stderr := runWAFEmergencyCommand(t, server.URL, "check", "--id", "GM-0001", "--rule-file", good); code != 0 || !strings.Contains(out, "SecLang id 10001") {
		t.Fatalf("check exit=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, _, stderr := runWAFEmergencyCommand(t, server.URL, "check", "--id", "GM-0002", "--rule-file", good); code != 1 || !strings.Contains(stderr, "must be 10002") {
		t.Fatalf("check with the wrong id: exit=%d stderr=%q", code, stderr)
	}
	if writes != 0 {
		t.Fatalf("list/check wrote %d times", writes)
	}
}

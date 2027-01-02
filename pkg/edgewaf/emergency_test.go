package edgewaf

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

func emergencyRule(id, mode, rule string) api.EdgeWAFEmergencyRule {
	return api.EdgeWAFEmergencyRule{ID: id, Title: "test " + id, Reference: "CVE-2026-0001", Mode: mode, Rule: rule}
}

const jndiRule = `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1,t:none,t:lowercase,msg:'JNDI lookup in a header'"`

func emergencySample(header map[string]string, uri string, body string) gateway.WAFSample {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	s := gateway.WAFSample{AppID: "app-1", Method: "GET", Host: "shop.example.com", URI: uri, Proto: "HTTP/1.1", Header: h, ClientIP: "203.0.113.7"}
	if body != "" {
		s.Method, s.Body = "POST", []byte(body)
		s.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return s
}

// adr: 20261202210153 — an active emergency rule matches in-path for any
// app; an app's exclusion and the off mode stop it.
func TestEmergencyEngineMatches(t *testing.T) {
	chain := `SecRule REQUEST_URI "@beginsWith /api/upload" "id:10002,phase:2,chain,msg:'path traversal in upload'"
  SecRule ARGS_POST:name "@contains ../" "t:urlDecodeUni"`
	e, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule),
		emergencyRule("GM-0002", api.EdgeWAFEmergencyModeObserve, chain),
		emergencyRule("GM-0003", api.EdgeWAFEmergencyModeOff, `SecRule REQUEST_URI "@contains /" "id:10003,phase:1"`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Active() != 2 {
		t.Fatalf("active = %d, want 2", e.Active())
	}
	ids := func(ms []EmergencyMatch) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Rule.ID+"/"+m.Rule.Mode)
		}
		return strings.Join(out, ",")
	}
	for name, tc := range map[string]struct {
		s       gateway.WAFSample
		exclude []string
		want    string
	}{
		"jndi header":         {emergencySample(map[string]string{"User-Agent": "${JNDI:ldap://x/a}"}, "/", ""), nil, "GM-0001/block"},
		"excluded":            {emergencySample(map[string]string{"User-Agent": "${jndi:ldap://x/a}"}, "/", ""), []string{"GM-0001"}, ""},
		"clean":               {emergencySample(map[string]string{"User-Agent": "curl/8"}, "/", ""), nil, ""},
		"chain in body":       {emergencySample(nil, "/api/upload", "name=..%2F..%2Fetc%2Fpasswd"), nil, "GM-0002/observe"},
		"chain, other path":   {emergencySample(nil, "/api/other", "name=../x"), nil, ""},
		"off rule never runs": {emergencySample(nil, "/anything", ""), nil, ""},
	} {
		got, err := e.Check(tc.s, tc.exclude)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ids(got) != tc.want {
			t.Errorf("%s: matches = %q, want %q", name, ids(got), tc.want)
		}
		for _, m := range got {
			if m.UUID != api.EdgeWAFEmergencyRuleUUID(m.Rule.ID) {
				t.Errorf("%s: uuid %s", name, m.UUID)
			}
		}
	}

	var none *EmergencyEngine
	if got, err := none.Check(emergencySample(nil, "/", ""), nil); err != nil || got != nil || none.Active() != 0 {
		t.Fatalf("nil engine: %v %v", got, err)
	}
	empty, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{})
	if err != nil || empty.Active() != 0 {
		t.Fatalf("empty set: %v", err)
	}
}

// adr: 20261202210153 — the frame: one SecRule with the GM id, request
// phases, and no action or operator that acts beyond matching.
func TestEmergencyFrameRefusals(t *testing.T) {
	for name, rule := range map[string]string{
		"wrong id":          `SecRule ARGS "@rx x" "id:10009,phase:1"`,
		"no id":             `SecRule ARGS "@rx x" "phase:1"`,
		"response phase":    `SecRule ARGS "@rx x" "id:10001,phase:3"`,
		"no phase":          `SecRule ARGS "@rx x" "id:10001"`,
		"deny":              `SecRule ARGS "@rx x" "id:10001,phase:1,deny,status:403"`,
		"ctl":               `SecRule ARGS "@rx x" "id:10001,phase:1,ctl:ruleEngine=Off"`,
		"setvar":            `SecRule ARGS "@rx x" "id:10001,phase:1,setvar:tx.anomaly_score=+5"`,
		"nolog":             `SecRule ARGS "@rx x" "id:10001,phase:1,nolog"`,
		"SecAction":         `SecAction "id:10001,phase:1,pass"`,
		"engine directive":  "SecRuleEngine Off\n" + `SecRule ARGS "@rx x" "id:10001,phase:1"`,
		"two rules":         `SecRule ARGS "@rx x" "id:10001,phase:1"` + "\n" + `SecRule ARGS "@rx y" "id:10001,phase:1"`,
		"chained id":        `SecRule ARGS "@rx x" "id:10001,phase:1,chain"` + "\n" + `SecRule ARGS "@rx y" "id:10002"`,
		"dangling chain":    `SecRule ARGS "@rx x" "id:10001,phase:1,chain"`,
		"inspectFile":       `SecRule FILES_TMPNAMES "@inspectFile /bin/sh" "id:10001,phase:2"`,
		"pmFromFile":        `SecRule ARGS "@pmFromFile words.txt" "id:10001,phase:2"`,
		"unterminated":      `SecRule ARGS "@rx x "id:10001,phase:1"`,
		"compile failure":   `SecRule ARGS "@rx (" "id:10001,phase:1"`,
		"unknown transform": `SecRule ARGS "@rx x" "id:10001,phase:1,t:nope"`,
		// Coraza reads a backslash as escaping the next byte, so `\\'`
		// would close the quote for it and not for a naive parser: deny
		// hides inside tag for one and runs for the other.
		"escaped quote hides deny": `SecRule ARGS "@rx x" "id:10001,phase:1,msg:'a\\',tag:'b,deny,tag:c\\'"`,
		"quoted variables":         `SecRule "ARGS" "@rx x" "id:10001,phase:1"`,
		"text after actions":       `SecRule ARGS "@rx x" "id:10001,phase:1" "deny"`,
		"leading quote":            `SecRule ARGS "@rx x" "'x,deny',id:10001,phase:1"`,
		// Coraza skips blank and comment lines inside a continuation and
		// joins with no space: the second "rule" becomes part of the
		// first one's action list, ctl included.
		"continuation over a blank line":   `SecRule ARGS "@rx x" "id:10001,phase:1,chain,tag:x"\` + "\n\n" + `SecRule ARGS "@rx ,ctl:ruleRemoveById=10002,tag:" "t:none"`,
		"continuation over a comment line": `SecRule ARGS "@rx x" "id:10001,phase:1,chain,tag:x"\` + "\n# note\n" + `SecRule ARGS "@rx ,ctl:ruleRemoveById=10002,tag:" "t:none"`,
		"backticks":                        "SecRule ARGS \"@rx x\" `\n\"id:10001,phase:1\"\n`",
	} {
		if _, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
			emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, rule),
		}}); err == nil {
			t.Errorf("%s: compiled, want a refusal", name)
		}
	}
	// A rule that is off is framed too, so switching it on cannot fail on
	// its frame.
	if _, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeOff, `SecRule ARGS "@rx x" "id:10001,phase:1,deny"`),
	}}); err == nil {
		t.Error("an off rule with deny compiled")
	}
	// Coraza takes quoted action values, so the frame does too.
	if _, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, `SecRule ARGS "@rx x" "id:'10001',phase:'1'"`),
	}}); err != nil {
		t.Errorf("quoted id and phase refused: %v", err)
	}
}

// adr: 20261202210153 — the set's shape.
func TestEmergencyRuleSetValidate(t *testing.T) {
	ok := emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, jndiRule)
	for name, set := range map[string][]api.EdgeWAFEmergencyRule{
		"bad id":       {emergencyRule("GM-1", "observe", jndiRule)},
		"zero id":      {emergencyRule("GM-0000", "observe", jndiRule)},
		"duplicate":    {ok, ok},
		"bad mode":     {emergencyRule("GM-0001", "warn", jndiRule)},
		"no reference": {{ID: "GM-0001", Title: "t", Mode: "observe", Rule: jndiRule}},
		"too big":      {emergencyRule("GM-0001", "observe", strings.Repeat("x", api.EdgeWAFEmergencyRuleBytes+1))},
	} {
		if prob := (api.EdgeWAFEmergencyRuleSet{Rules: set}).Validate(); prob == nil {
			t.Errorf("%s: valid, want a problem", name)
		}
	}
	many := make([]api.EdgeWAFEmergencyRule, api.EdgeWAFEmergencyRulesMax+1)
	if prob := (api.EdgeWAFEmergencyRuleSet{Rules: many}).Validate(); prob == nil {
		t.Error("too many rules valid")
	}
	if a, b := api.EdgeWAFEmergencyRuleUUID("GM-0001"), api.EdgeWAFEmergencyRuleUUID("GM-0002"); a == b || a != api.EdgeWAFEmergencyRuleUUID("GM-0001") {
		t.Errorf("uuids not stable and distinct: %s %s", a, b)
	}
}

func emergencyJSON(t testing.TB, rules ...api.EdgeWAFEmergencyRule) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(api.EdgeWAFEmergencyRuleSet{Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// adr: 20261202210153 decision 4 — a value a gateway cannot compile is
// refused whole and the previous set stays.
func TestEmergencyRulesSet(t *testing.T) {
	rules := NewEmergencyRules(nil)
	i := New(&recordingObserver{}, nil).WithEmergencyRules(rules)
	if active, _ := i.EmergencyRulesActive(nil); active {
		t.Fatal("active before any value applied")
	}
	if err := rules.Set(emergencyJSON(t, emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule))); err != nil {
		t.Fatal(err)
	}
	if active, body := i.EmergencyRulesActive(nil); !active || body {
		t.Fatalf("active=%v body=%v, want a phase-1 rule active", active, body)
	}
	for name, raw := range map[string]json.RawMessage{
		"bad SecLang":   emergencyJSON(t, emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, `SecRule ARGS "@rx x" "id:10001,phase:1,deny"`)),
		"unknown field": json.RawMessage(`{"rules":[],"mode":"block"}`),
		"not json":      json.RawMessage(`{`),
		// An off rule is compiled too, so turning it on cannot fail.
		"off rule that does not compile": emergencyJSON(t, emergencyRule("GM-0001", api.EdgeWAFEmergencyModeOff, `SecRule ARGS "@rx (" "id:10001,phase:1"`)),
	} {
		if err := rules.Set(raw); err == nil {
			t.Errorf("%s: applied, want an error", name)
		}
	}
	if res := i.CheckEmergency(emergencySample(map[string]string{"User-Agent": "${jndi:x}"}, "/", ""), nil); len(res.Matches) != 1 {
		t.Fatalf("after refused values, matches = %+v, want the previous set's", res.Matches)
	}
	body := `SecRule ARGS_POST "@contains ../" "id:10002,phase:2"`
	if err := rules.Set(emergencyJSON(t, emergencyRule("GM-0002", api.EdgeWAFEmergencyModeObserve, body))); err != nil {
		t.Fatal(err)
	}
	if _, body := i.EmergencyRulesActive(nil); !body {
		t.Error("a phase-2 rule does not ask for the body")
	}
	if active, body := i.EmergencyRulesActive([]string{"GM-0002"}); active || body {
		t.Errorf("app excluding the only rule: active=%v body=%v, want neither", active, body)
	}
	if err := rules.Set(emergencyJSON(t, emergencyRule("GM-0002", api.EdgeWAFEmergencyModeOff, body))); err != nil {
		t.Fatal(err)
	}
	if active, _ := i.EmergencyRulesActive(nil); active {
		t.Error("off rule still active")
	}
	if err := rules.SetVersion(emergencyJSON(t, emergencyRule("GM-0002", api.EdgeWAFEmergencyModeOff, body)), 7); err != nil {
		t.Fatal(err)
	}
	if v, loaded := rules.Running(); v != 7 || !loaded {
		t.Errorf("running = %d, %v; want 7", v, loaded)
	}
	if _, loaded := NewEmergencyRules(nil).Running(); loaded {
		t.Error("a new set reports a loaded version")
	}
}

// adr: 20261202210153 decision 5 — the check has its own in-path slots and
// per-app budget, and fails open when it cannot afford to run.
func TestCheckEmergency(t *testing.T) {
	rules := NewEmergencyRules(nil)
	if err := rules.Set(emergencyJSON(t, emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule))); err != nil {
		t.Fatal(err)
	}
	attack := emergencySample(map[string]string{"User-Agent": "${jndi:ldap://x/a}"}, "/", "")

	i := New(&recordingObserver{}, nil).WithEmergencyRules(rules)
	res := i.CheckEmergency(attack, nil)
	if res.Outcome != gateway.WAFInlineDetected || len(res.Matches) != 1 || res.Seconds <= 0 {
		t.Fatalf("result = %+v, want one timed match", res)
	}
	if m := res.Matches[0]; m.ID != "GM-0001" || m.Mode != api.EdgeWAFEmergencyModeBlock || m.SecLangID != 10001 ||
		m.RuleUUID != api.EdgeWAFEmergencyRuleUUID("GM-0001") || m.Reference != "CVE-2026-0001" {
		t.Errorf("match = %+v", m)
	}
	if res := i.CheckEmergency(attack, []string{"GM-0001"}); res.Outcome != gateway.WAFInlineClean {
		t.Errorf("excluded = %+v, want clean", res)
	}
	if res := New(&recordingObserver{}, nil).CheckEmergency(attack, nil); res.Outcome != gateway.WAFInlineClean {
		t.Errorf("no rules = %+v, want clean", res)
	}

	// Emergency checks have their own slots and budget: kind=waf checks
	// that hold every inline slot and spent the app's inline budget do not
	// stop them (an attacker flooding their own kind=waf app cannot switch
	// emergency rules off), and they spend nothing kind=waf checks need.
	inlineFull, _ := newClockedInspector(&recordingObserver{})
	inlineFull.WithEmergencyRules(rules)
	fillInlineSlots(inlineFull)
	for inlineFull.admitInline(attack.AppID, "", estimateInline(0)) {
	}
	if res := inlineFull.CheckEmergency(attack, nil); res.Outcome != gateway.WAFInlineDetected {
		t.Errorf("inline slots and budget spent = %+v, want detected", res)
	}
	fresh, _ := newClockedInspector(&recordingObserver{})
	fresh.WithEmergencyRules(rules)
	for range 100 {
		fresh.CheckEmergency(attack, nil)
	}
	if !fresh.admitInline(attack.AppID, "", estimateInline(0)) {
		t.Error("emergency checks spent the app's inline budget")
	}

	busy := New(&recordingObserver{}, nil).WithEmergencyRules(rules)
	for {
		if ok, _ := busy.emergencySlots.acquire("test-filler", 0); !ok {
			break
		}
	}
	if res := busy.CheckEmergency(attack, nil); res.Outcome != gateway.WAFInlineSkipped || res.SkipReason != gateway.WAFInlineSkipBusy {
		t.Errorf("no slot = %+v, want skipped (busy)", res)
	}

	// Amendment 5: with every slot busy and the request's own network
	// holding its share of them, the check is refused, not waved through.
	flooded := New(&recordingObserver{}, nil).WithEmergencyRules(rules)
	network := emergencyNetworkKey(attack.AppID, attack.ClientIP)
	for {
		if ok, _, _ := flooded.emergencySlots.acquireFor("test-filler", network, 0); !ok {
			break
		}
	}
	res = flooded.CheckEmergency(attack, nil)
	if res.Outcome != gateway.WAFInlineSkipped || res.SkipReason != gateway.WAFInlineSkipNetworkBudget || !res.Refuse {
		t.Errorf("own network holding the slots = %+v, want refused (network_budget)", res)
	}
	if res := flooded.CheckEmergency(attack, []string{"GM-0001"}); res.Refuse {
		t.Errorf("own network holding the slots, block rule excluded = %+v, want passed, not refused", res)
	}

	broke, _ := newClockedInspector(&recordingObserver{})
	broke.WithEmergencyRules(rules)
	for broke.admitEmergency(attack.AppID, "", estimateEmergency()) == "" {
	}
	if res := broke.CheckEmergency(attack, nil); res.Outcome != gateway.WAFInlineSkipped || res.SkipReason != gateway.WAFInlineSkipBudget {
		t.Errorf("budget spent = %+v, want skipped (budget)", res)
	}
}

// BenchmarkCheckEmergency50 is decision 5's latency gate: 50 active rules
// (half reading the body) over a benign form POST. p95 must stay under
// 0.3 ms on the reference node.
func BenchmarkCheckEmergency50(b *testing.B) {
	var rules []api.EdgeWAFEmergencyRule
	for n := 1; n <= api.EdgeWAFEmergencyRulesMax; n++ {
		id := fmt.Sprintf("GM-%04d", n)
		rule := fmt.Sprintf(`SecRule REQUEST_HEADERS|REQUEST_URI "@rx (?i)\$\{(?:jndi|env|sys)%d:" "id:%d,phase:1,t:none,t:urlDecodeUni"`, n, 10000+n)
		if n%2 == 0 {
			rule = fmt.Sprintf(`SecRule ARGS "@contains ../exploit%d" "id:%d,phase:2,t:none,t:urlDecodeUni"`, n, 10000+n)
		}
		rules = append(rules, emergencyRule(id, api.EdgeWAFEmergencyModeBlock, rule))
	}
	e, err := CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: rules})
	if err != nil {
		b.Fatal(err)
	}
	s := emergencySample(map[string]string{"User-Agent": "Mozilla/5.0", "Accept": "text/html"}, "/api/orders?page=2", "sku=A-100&qty=2&note=leave+at+the+door")
	b.ReportAllocs()
	for b.Loop() {
		if m, err := e.Check(s, nil); err != nil || len(m) != 0 {
			b.Fatalf("%v %v", m, err)
		}
	}
}

// adr: 20261202210153 — a match from the phases that ran is acted on even
// when processing the body failed; an error alone fails open.
func TestEmergencyResultKeepsMatchesOnError(t *testing.T) {
	r := emergencyRule("GM-0001", api.EdgeWAFEmergencyModeBlock, jndiRule)
	m := []EmergencyMatch{{Rule: r, UUID: api.EdgeWAFEmergencyRuleUUID(r.ID)}}
	bodyErr := errors.New("process request body: bad multipart")
	if res := emergencyResult(m, bodyErr, 0); res.Outcome != gateway.WAFInlineDetected || len(res.Matches) != 1 || res.Matches[0].Mode != api.EdgeWAFEmergencyModeBlock {
		t.Errorf("match with error = %+v, want the block match", res)
	}
	if res := emergencyResult(nil, bodyErr, 0); res.Outcome != gateway.WAFInlineError {
		t.Errorf("error alone = %+v, want error", res)
	}
	if res := emergencyResult(nil, nil, 0); res.Outcome != gateway.WAFInlineClean {
		t.Errorf("nothing = %+v, want clean", res)
	}
}

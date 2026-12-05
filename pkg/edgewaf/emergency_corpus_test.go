package edgewaf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
)

// corpusRequest is one line of a corpus scripts/waf-fp-corpus/convert.py
// writes.
type corpusRequest struct {
	Source  string              `json:"source"`
	ID      string              `json:"id"`
	Label   string              `json:"label"`
	Method  string              `json:"method"`
	URI     string              `json:"uri"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

func (r corpusRequest) sample() gateway.WAFSample {
	h := http.Header{}
	host := "shop.example.com"
	for k, vs := range r.Headers {
		if strings.EqualFold(k, "Host") && len(vs) > 0 {
			host = vs[0]
			continue
		}
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	if r.Body != "" && h.Get("Content-Type") == "" {
		h.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	method := r.Method
	if method == "" {
		method = "GET"
	}
	uri := r.URI
	if uri == "" {
		uri = "/"
	}
	return gateway.WAFSample{AppID: "app-1", Method: method, Host: host, URI: uri, Proto: "HTTP/1.1",
		Header: h, Body: []byte(r.Body), ClientIP: "203.0.113.7"}
}

// adr: 20261202210153 — the starter library leaves real benign traffic alone.
// FAAS_WAF_FP_CORPUS names JSONL corpora (comma-separated) built by
// scripts/waf-fp-corpus/convert.py: a request labelled benign that matches
// any rule fails; labelled attacks report the share their rule caught, and
// matches on other attacks are only listed. Without the variable it skips.
// FAAS_WAF_EMERGENCY_LIBRARY checks a candidate rule set instead of the
// starter library.
func TestEmergencyLibraryCorpus(t *testing.T) {
	paths := os.Getenv("FAAS_WAF_FP_CORPUS")
	if paths == "" {
		t.Skip("FAAS_WAF_FP_CORPUS not set (see scripts/waf-fp-corpus/convert.py)")
	}
	libPath := emergencyLibraryPath
	if p := os.Getenv("FAAS_WAF_EMERGENCY_LIBRARY"); p != "" {
		libPath = p
	}
	e, err := CompileEmergency(loadEmergencyLibraryFrom(t, libPath))
	if err != nil {
		t.Fatal(err)
	}
	type tally struct{ total, matched int }
	bySource := map[string]*tally{}
	attacks := map[string]*tally{}
	var benignHits, otherHits, missed []string
	for _, path := range strings.Split(paths, ",") {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range bytes.Lines(raw) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var r corpusRequest
			if err := json.Unmarshal(line, &r); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			got, err := e.Check(r.sample(), nil)
			if err != nil {
				t.Fatalf("%s %s: %v", r.Source, r.ID, err)
			}
			var ids []string
			for _, m := range got {
				ids = append(ids, m.Rule.ID)
			}
			key := r.Source + " " + r.Label
			if strings.HasPrefix(r.Label, "attack:") {
				key = r.Source + " attack"
			}
			if bySource[key] == nil {
				bySource[key] = &tally{}
			}
			bySource[key].total++
			if len(ids) > 0 {
				bySource[key].matched++
			}
			switch {
			case r.Label == "benign" && len(ids) > 0:
				benignHits = append(benignHits, fmt.Sprintf("%v %s %s %s", ids, r.ID, r.Method, clip(r.URI)))
			case strings.HasPrefix(r.Label, "attack:"):
				want := strings.TrimPrefix(r.Label, "attack:")
				if attacks[want] == nil {
					attacks[want] = &tally{}
				}
				attacks[want].total++
				if slices.Contains(ids, want) {
					attacks[want].matched++
				} else {
					missed = append(missed, fmt.Sprintf("%s %s %s body=%s", want, r.ID, clip(r.URI), clip(r.Body)))
				}
			case len(ids) > 0:
				otherHits = append(otherHits, fmt.Sprintf("%v %s", ids, r.ID))
			}
		}
	}
	keys := make([]string, 0, len(bySource))
	for k := range bySource {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("%-16s %6d requests, %d matched", k, bySource[k].total, bySource[k].matched)
	}
	rules := make([]string, 0, len(attacks))
	for rule := range attacks {
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	for _, rule := range rules {
		t.Logf("%s caught %d of %d labelled attacks", rule, attacks[rule].matched, attacks[rule].total)
	}
	for _, m := range missed {
		t.Logf("attack missed: %s", m)
	}
	for _, h := range otherHits {
		t.Logf("other attack matched: %s", h)
	}
	for _, h := range benignHits {
		t.Errorf("benign request matched: %s", h)
	}
}

func clip(s string) string {
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

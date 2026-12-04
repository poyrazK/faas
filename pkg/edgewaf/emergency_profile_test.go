package edgewaf

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// emergencyLoadSet is the WAF load test's emergency set
// (cmd/e2e wafEmergencyLoadRules): the starter library, then generated rules
// of the same four shapes, n rules in all.
func emergencyLoadSet(b testing.TB, n int) api.EdgeWAFEmergencyRuleSet {
	b.Helper()
	set := loadEmergencyLibrary(b)
	if len(set.Rules) > n {
		set.Rules = set.Rules[:n]
	}
	for num := len(set.Rules) + 1; len(set.Rules) < n; num++ {
		id := 10000 + num
		var rule string
		switch num % 4 {
		case 0:
			rule = fmt.Sprintf(`SecRule REQUEST_URI|REQUEST_HEADERS|ARGS "@rx (?:gm%04d|cve-2026-%04d)[^a-z]{0,8}(?:exec|eval)\(" "id:%d,phase:2,t:none,t:urlDecodeUni,t:lowercase,msg:'load rule'"`, num, num, id)
		case 1:
			rule = fmt.Sprintf(`SecRule REQUEST_HEADERS|REQUEST_COOKIES "@pm probe%04da probe%04db probe%04dc" "id:%d,phase:1,t:none,t:lowercase,msg:'load rule'"`, num, num, num, id)
		case 2:
			rule = fmt.Sprintf(`SecRule ARGS_NAMES|ARGS "@rx ^(?:__gm%04d|x-gm%04d)" "id:%d,phase:2,t:none,t:urlDecodeUni,msg:'load rule'"`, num, num, id)
		default:
			rule = fmt.Sprintf("SecRule REQUEST_URI \"@beginsWith /gm%04d/\" \"id:%d,phase:1,chain,msg:'load rule'\"\n  SecRule REQUEST_HEADERS:user-agent \"@contains gm-scanner\" \"t:lowercase\"", num, id)
		}
		set.Rules = append(set.Rules, emergencyRule(fmt.Sprintf("GM-%04d", num), api.EdgeWAFEmergencyModeObserve, rule))
	}
	return set
}

// emergencyLoadSamples are the load corpus's benign requests: a browser page
// load with cookies, an API call, a query string and a JSON body.
func emergencyLoadSamples() map[string]gateway.WAFSample {
	browser := map[string]string{
		"User-Agent":      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-GB,en;q=0.9",
		"Cookie":          "_ga=GA1.1.1234567890.1697040000; session=eyJ1aWQiOjQyfQ.c2lnbmF0dXJl; theme=dark",
		"Referer":         "https://app.example.test/dashboard?tab=overview",
	}
	client := map[string]string{
		"User-Agent":    "Go-http-client/1.1",
		"Accept":        "application/json",
		"Authorization": "Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ1c2VyXzQyIn0.dGhpc2lzYXNpZ25hdHVyZQ",
	}
	body := jsonSample("/api/orders", `{"customer":{"id":"cus_42","email":"ada@example.test"},"items":[{"sku":"A-100","qty":2}],"note":"leave at the door"}`)
	body.Header.Set("User-Agent", "Go-http-client/1.1")
	return map[string]gateway.WAFSample{
		"browser": emergencySample(browser, "/", ""),
		"api":     emergencySample(client, "/api/v1/users/42?include=profile,settings", ""),
		"query":   emergencySample(browser, "/search?q="+url.QueryEscape("O'Brien's pub & grill"), ""),
		"body":    body,
	}
}

// BenchmarkCheckEmergencyLoad is the per-check cost of the load test's
// emergency set, by set size and request shape. Profile it with
// -cpuprofile to see where a check's fixed cost goes.
func BenchmarkCheckEmergencyLoad(b *testing.B) {
	for _, n := range []int{0, 5, 50} {
		var e *EmergencyEngine
		if n > 0 {
			var err error
			if e, err = CompileEmergency(emergencyLoadSet(b, n)); err != nil {
				b.Fatal(err)
			}
		} else {
			// One rule that never matches: the cost of a transaction alone.
			var err error
			if e, err = CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
				emergencyRule("GM-0001", api.EdgeWAFEmergencyModeObserve, `SecRule REQUEST_METHOD "@streq NEVER" "id:10001,phase:1,t:none"`),
			}}); err != nil {
				b.Fatal(err)
			}
		}
		for name, s := range emergencyLoadSamples() {
			b.Run(fmt.Sprintf("rules=%d/%s", max(n, 1), name), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := e.Check(s, nil); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

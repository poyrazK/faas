package webagent_test

// adr: 20261223163000

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/webagent"
)

func TestAppName(t *testing.T) {
	for origin, want := range map[string]string{
		"https://www.acme.com":                                   "acme-agent",
		"https://acme.co.uk":                                     "acme-agent",
		"https://docs.acme.com":                                  "docs-acme-agent",
		"https://24hours.example.com":                            "site-24hours-example-agent",
		"https://xn--bcher-kva.de":                               "xn--bcher-kva-agent",
		"https://a-very-long-name-of-a-company-that-goes-on.com": "a-very-long-name-of-a-company-that-agent",
	} {
		if got := webagent.AppName(origin); got != want {
			t.Errorf("AppName(%q) = %q, want %q", origin, got, want)
		}
	}
}

func TestScriptTag(t *testing.T) {
	if got := webagent.ScriptTag("https://a.dev/", "#112233"); got != `<script src="https://a.dev/agent.js" data-color="#112233" defer></script>` {
		t.Error(got)
	}
	if got := webagent.ScriptTag("https://a.dev", `"><b>`); got != `<script src="https://a.dev/agent.js" defer></script>` {
		t.Error(got)
	}
}

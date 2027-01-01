package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestLongestPrefixPrice(t *testing.T) {
	entries := []api.OutboundAIPriceEntry{{ModelPrefix: "*", InputMillicentsPerMTok: 1}, {ModelPrefix: "gpt-", InputMillicentsPerMTok: 2}, {ModelPrefix: "gpt-4o", InputMillicentsPerMTok: 3}}
	for model, want := range map[string]int64{"gpt-4o-mini": 3, "gpt-5": 2, "claude": 1} {
		if got, ok := longestPrefixPrice(entries, model); !ok || got.InputMillicentsPerMTok != want {
			t.Errorf("%s = %d, %t, want %d", model, got.InputMillicentsPerMTok, ok, want)
		}
	}
	if _, ok := longestPrefixPrice(entries[1:], "claude"); ok {
		t.Error("a model without an entry has a price")
	}
}

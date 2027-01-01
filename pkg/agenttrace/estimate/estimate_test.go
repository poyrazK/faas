// adr: 20261228150000
package estimate_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/outbound/aiprices"
)

func TestCost(t *testing.T) {
	entry, ok := aiprices.Default().Lookup("anthropic", "claude-haiku-5-5")
	if !ok {
		t.Fatal("the catalog lost claude-haiku-5-5")
	}
	p := entry.Price
	for name, tc := range map[string]struct {
		provider, model       string
		input, output, cached int64
		want                  int64
		ok                    bool
	}{
		"plain":                         {"anthropic", "claude-haiku-5-5", 1000, 10, 0, 1000*p.Input + 10*p.Output, true},
		"cached is part of input":       {"Anthropic", "claude-haiku-5-5", 1000, 0, 400, 600*p.Input + 400*p.CachedInput, true},
		"cached beside input":           {"anthropic", "claude-haiku-5-5", 10, 0, 400, 10*p.Input + 400*p.CachedInput, true},
		"a long prompt costs more":      {"anthropic", "claude-haiku-5-5", 200_000, 1, 0, 5 * (200_000*p.Input + p.Output), true},
		"provider from the model":       {"", "claude-haiku-5-5", 1, 0, 0, p.Input, true},
		"a provider with other prices":  {"openrouter", "claude-haiku-5-5", 1, 0, 0, 0, false},
		"no tokens":                     {"anthropic", "claude-haiku-5-5", 0, 0, 0, 0, false},
		"a model nobody prices":         {"anthropic", "my-model", 5, 5, 0, 0, false},
		"neither provider nor a family": {"", "llama3", 5, 5, 0, 0, false},
	} {
		got, ok := estimate.Cost(tc.provider, tc.model, tc.input, tc.output, tc.cached)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: %d, %v; want %d, %v", name, got, ok, tc.want, tc.ok)
		}
	}
	for _, provider := range []string{"openai", "openai.chat", "azure.ai.openai", "azure_openai"} {
		if _, ok := estimate.Cost(provider, "gpt-4o-2024-08-06", 1, 1, 0); !ok {
			t.Errorf("%s: gpt-4o has no price", provider)
		}
	}
	for _, provider := range []string{"google.generative-ai", "gcp.gemini", "gcp.vertex_ai"} {
		if _, ok := estimate.Cost(provider, "gemini-2.5-pro", 1, 1, 0); !ok {
			t.Errorf("%s: gemini-2.5-pro has no price", provider)
		}
	}
}

func TestMillicentsRoundsUp(t *testing.T) {
	for micros, want := range map[int64]int64{0: 0, 1: 1, 1_000_000: 1, 1_000_001: 2} {
		if got := estimate.Millicents(micros); got != want {
			t.Errorf("%d: %d, want %d", micros, got, want)
		}
	}
}

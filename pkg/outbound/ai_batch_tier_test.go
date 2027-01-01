package outbound

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261027132936 — a batch's long-context tier applies to each request's
// prompt, not to the batch's total (amendment 5).
func TestBatchPricesEachRequestByItself(t *testing.T) {
	line := func(input, output string) string {
		return `{"response":{"status_code":200,"body":{"model":"gpt-5.6-sol","object":"response","usage":{"input_tokens":` +
			input + `,"output_tokens":` + output + `}}}}` + "\n"
	}
	for _, tc := range []struct {
		name, results string
		want          int64
	}{
		// 1,000,000 input at $5 and 500,000 output at $30 per million.
		{"short requests", strings.Repeat(line("1000", "500"), 1_000), 500_000 + 1_500_000},
		// One request above 272,000 tokens pays 2x input and 1.5x output.
		{"one long request", line("300000", "1000") + line("1000", "1000"), 300_000 + 4_500 + 500 + 3_000},
	} {
		reader := &batchResultReader{integration: Integration{AIProvider: api.OutboundAIProviderOpenAI}, totals: map[string]aiBatchTotal{}}
		if _, err := reader.Write([]byte(tc.results)); err != nil {
			t.Fatal(err)
		}
		reader.finish()
		if got := reader.totals["gpt-5.6-sol"].cost; got.roundedUp() != tc.want {
			t.Errorf("%s cost = %+v, want %d", tc.name, got, tc.want)
		}
	}
}

func TestExactCostPlusCarriesFractions(t *testing.T) {
	half := aiExactCost{Millicents: 1, Fraction: aiCostFractionScale / 2}
	if got := half.plus(half); got != (aiExactCost{Millicents: 3}) {
		t.Fatalf("1.5 + 1.5 = %+v", got)
	}
	most := aiExactCost{Millicents: api.MaxOutboundAICostMillicents}
	if got := most.plus(half); got != most {
		t.Fatalf("the cap moved: %+v", got)
	}
}

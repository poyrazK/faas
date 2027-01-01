package releasenotes

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeModels []api.AISuppliedModel

func (m fakeModels) Models(context.Context, bool) ([]api.AISuppliedModel, error) { return m, nil }
func (fakeModels) Connect(context.Context, string, int) (string, error)          { return "gregale", nil }

func TestChooseModel(t *testing.T) {
	chat := func(name string, price, output int64) api.AISuppliedModel {
		return api.AISuppliedModel{Name: name, Kind: api.AIModelKindChat, OutputMillicentsPerMTok: price, ContextTokens: 128_000, MaxOutputTokens: output}
	}
	served := fakeModels{chat("large", 900, 8192), chat("small", 40, 8192), chat("tiny", 1, 64),
		{Name: "embed", Kind: api.AIModelKindEmbeddings, OutputMillicentsPerMTok: 0, ContextTokens: 128_000, MaxOutputTokens: 8192}}
	own := uuid.NewString()
	for _, tc := range []struct {
		name, integration, model string
		models                   Models
		want                     SummaryModel
	}{
		{"cheapest that fits", "", "", served, SummaryModel{"gregale", "small"}},
		{"named", "", "large", served, SummaryModel{"gregale", "large"}},
		{"embeddings model", "", "embed", served, SummaryModel{}},
		{"no Gregale models", "", "", nil, SummaryModel{}},
		{"own integration", own, "gpt-x", nil, SummaryModel{own, "gpt-x"}},
		{"own integration without a model", own, " ", nil, SummaryModel{}},
		{"unknown integration", "nope", "gpt-x", served, SummaryModel{}},
	} {
		got, problem, err := ChooseModel(context.Background(), state.NewMemStore(), tc.models, uuid.NewString(), tc.integration, tc.model)
		if err != nil || got != tc.want || (problem == nil) == (tc.want == SummaryModel{}) {
			t.Errorf("%s: %+v, problem %v, err %v; want %+v", tc.name, got, problem, err, tc.want)
		}
	}
}

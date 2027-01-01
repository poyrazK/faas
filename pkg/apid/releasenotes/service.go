package releasenotes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Models is the catalog of Gregale-supplied models (pkg/aimodels).
type Models interface {
	Models(ctx context.Context, onlyServed bool) ([]api.AISuppliedModel, error)
	Connect(ctx context.Context, accountID string, maxIntegrations int) (string, error)
}

// SummaryModel is who writes a summary and who pays for it.
type SummaryModel struct {
	IntegrationID string
	Model         string
}

func modelProblem(detail string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeReleaseNotesModel, "AI model needed", detail)
}

// ChooseModel picks the caller's integration and model or, without an
// integration, a Gregale-supplied model paid from the account's AI allowance.
// models is nil when the account has no Gregale-supplied models.
func ChooseModel(ctx context.Context, store state.ReleaseNotesStore, models Models, accountID, integrationID, model string) (SummaryModel, *api.Problem, error) {
	model = strings.TrimSpace(model)
	if len(model) > 200 {
		return SummaryModel{}, api.ErrValidation("model is too long"), nil
	}
	if integrationID != "" {
		ok, err := store.ReleaseNoteIntegrationUsable(ctx, accountID, integrationID)
		switch {
		case err != nil:
			return SummaryModel{}, nil, fmt.Errorf("check AI integration: %w", err)
		case !ok:
			return SummaryModel{}, modelProblem("integration_id must name one of the account's enabled AI integrations"), nil
		case model == "":
			return SummaryModel{}, modelProblem("name a model of this integration in model"), nil
		}
		return SummaryModel{IntegrationID: integrationID, Model: model}, nil, nil
	}
	if models == nil {
		return SummaryModel{}, modelProblem("this account has no Gregale AI models; name one of its AI integrations in integration_id and a model in model"), nil
	}
	served, err := models.Models(ctx, true)
	if err != nil {
		return SummaryModel{}, nil, fmt.Errorf("list AI models: %w", err)
	}
	chosen, ok := pickModel(served, model)
	if !ok {
		return SummaryModel{}, modelProblem("no such Gregale chat model; list them with `gregale ai models`"), nil
	}
	id, err := models.Connect(ctx, accountID, state.MaxCustomerOutboundIntegrations)
	if err != nil {
		return SummaryModel{}, nil, fmt.Errorf("connect Gregale AI models: %w", err)
	}
	return SummaryModel{IntegrationID: id, Model: chosen}, nil, nil
}

// pickModel is the named chat model, or the cheapest one that fits a summary.
func pickModel(served []api.AISuppliedModel, name string) (string, bool) {
	fits := slices.DeleteFunc(slices.Clone(served), func(m api.AISuppliedModel) bool {
		return m.Kind != api.AIModelKindChat || name != "" && m.Name != name ||
			name == "" && (m.MaxOutputTokens < api.ReleaseNotesSummaryOutputMaxTokens || m.ContextTokens < api.ReleaseNotesSummaryInputMaxBytes)
	})
	if len(fits) == 0 {
		return "", false
	}
	return slices.MinFunc(fits, func(a, b api.AISuppliedModel) int {
		return cmp.Or(cmp.Compare(a.OutputMillicentsPerMTok, b.OutputMillicentsPerMTok), cmp.Compare(a.Name, b.Name))
	}).Name, true
}

// SummaryProblem turns a store error into the caller's answer.
func SummaryProblem(err error, plan api.Plan) *api.Problem {
	if errors.Is(err, state.ErrReleaseNoteSummaryLimit) {
		limit := api.ReleaseNotesSummariesPerDay[plan.PlanIndex()]
		return api.NewProblem(http.StatusTooManyRequests, api.CodeReleaseNotesSummaryLimit, "Daily summary limit reached",
			fmt.Sprintf("this account asked for %d release summaries today, the limit of its plan; the count restarts at 00:00 UTC", limit)).
			WithLimit(int64(limit), int64(limit))
	}
	return nil
}

package main

// The model of `gregale agent create`: Claude with the developer's key, or one
// Gregale supplies, without a key (ADR-20261223163000 decision 9).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// webAgentOutputTokens is the starter's limits.outputTokensPerCall.
const webAgentOutputTokens = 16_000

type webAgentSuppliedModel struct {
	api.GregaleAIModel
	// connected reports that the account used Gregale's models before, so the
	// integration's settings may be another app's.
	connected bool
}

// findSuppliedModel settles which model the agent uses. On a rerun without
// --model it is the one agent.json names.
func (p *webAgentPlan) findSuppliedModel(ctx context.Context, client *api.Client) error {
	config, err := readWebAgentConfig(filepath.Join(p.dir, "agent.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	provider, _ := config["provider"].(string)
	if provider == "openai" {
		return fmt.Errorf("%s uses your own OpenAI setup, which this command does not manage; deploy it with gregale deploy", p.dir)
	}
	if p.model == "" {
		if p.model, _ = config["model"].(string); provider != addAIGregaleProvider {
			return nil
		}
	} else if strings.HasPrefix(p.model, "claude-") {
		return nil
	}
	if p.integrationID != "" || p.keyExplicit {
		return fmt.Errorf("%s is supplied by Gregale, so it needs no key and no --integration", p.model)
	}
	models, err := client.ListGregaleAIModels(ctx)
	if err != nil {
		return fmt.Errorf("look up the model %s: %w", p.model, err)
	}
	for _, m := range models.Items {
		if m.Name == p.model && m.Kind == api.AIModelKindChat {
			p.supplied = &webAgentSuppliedModel{GregaleAIModel: m}
			return nil
		}
	}
	return fmt.Errorf("%s is neither a Claude model nor a chat model Gregale supplies; list those with gregale ai model list", p.model)
}

// check refuses an account that cannot pay for one answer.
func (m *webAgentSuppliedModel) check(ctx context.Context, client *api.Client) error {
	credit, err := client.GetGregaleAICredit(ctx)
	if err != nil {
		return fmt.Errorf("read your credit for Gregale's models: %w", err)
	}
	if credit.AvailableMillicents <= 0 {
		return errors.New("you have no allowance or credit left for Gregale's models; buy some with gregale ai credit buy")
	}
	offers, err := client.ListOutboundIntegrationOffers(ctx)
	if err != nil {
		return fmt.Errorf("list integrations: %w", err)
	}
	m.connected = slices.ContainsFunc(offers.Items, func(o api.OutboundIntegrationOffer) bool { return o.CredentialSource == addAIGregaleProvider })
	return nil
}

// writeModel records the model in agent.json. A Claude model needs no
// provider there.
func (p *webAgentPlan) writeModel() error {
	return editWebAgentConfig(filepath.Join(p.dir, "agent.json"), func(config map[string]any) bool {
		if p.model == "" {
			p.model, _ = config["model"].(string)
		}
		changed := config["model"] != p.model
		config["model"] = p.model
		if p.supplied == nil {
			_, had := config["provider"]
			delete(config, "provider")
			return changed || had
		}
		changed = changed || config["provider"] != addAIGregaleProvider
		config["provider"] = addAIGregaleProvider
		limits, _ := config["limits"].(map[string]any)
		if _, set := limits["outputTokensPerCall"]; !set && p.supplied.MaxOutputTokens < webAgentOutputTokens {
			if limits == nil {
				limits = map[string]any{}
			}
			limits["outputTokensPerCall"], changed = p.supplied.MaxOutputTokens, true
			config["limits"] = limits
		}
		return changed
	})
}

// dailyTokens turns a daily cost into the tokens it buys at the model's
// highest price, so the cost can only be lower.
func (m *webAgentSuppliedModel) dailyTokens(cost int64) int64 {
	price := max(m.InputMillicentsPerMTok, m.OutputMillicentsPerMTok, 1)
	return max(cost*1_000_000/price, 1)
}

// setupSuppliedModel connects the app to Gregale's models and caps it. All the
// account's apps share that integration, so the agent's cap is its own and the
// integration's settings stay as another app may need them.
func (p *webAgentPlan) setupSuppliedModel(ctx context.Context, client *api.Client, result *webAgentResult) error {
	plan, err := addAIPlan{app: result.App, provider: addAIGregaleProvider, setEnv: true}.connectGregaleModels(ctx, client)
	if err != nil {
		return err
	}
	applied, err := plan.apply(ctx, client)
	if err != nil {
		return err
	}
	result.IntegrationID = applied.IntegrationID
	if result.DailyTokenLimit, err = p.capSuppliedModel(ctx, client, result.App, applied.IntegrationID); err != nil {
		return fmt.Errorf("set the agent's cap: %w", err)
	}
	offer, err := findOutboundIntegration(ctx, client, applied.IntegrationID)
	if err != nil {
		return fmt.Errorf("read the integration's caps: %w", err)
	}
	result.DailyCostLimitMillicents, result.VisitorDailyTokenLimit = offer.AIDailyCostLimitMillicents, offer.AIUserDailyTokenLimit
	if !p.tokensNamed && (p.supplied.connected || offer.AIUserDailyTokenLimit != nil) {
		return nil
	}
	policy := currentOutboundAIPolicy(offer)
	policy.UserDailyTokenLimit, policy.RequestLogEnabled = &p.visitorTokens, true
	if err := client.SetOutboundIntegrationAIPolicy(ctx, applied.IntegrationID, policy); err != nil {
		return fmt.Errorf("set the visitor cap: %w", err)
	}
	result.VisitorDailyTokenLimit = policy.UserDailyTokenLimit
	return nil
}

// capSuppliedModel gives the agent its daily token cap, and leaves the one a
// rerun finds unless --daily-cost names another.
func (p *webAgentPlan) capSuppliedModel(ctx context.Context, client *api.Client, app, integrationID string) (*int64, error) {
	if !p.costNamed {
		bindings, err := client.ListOutboundAppBindings(ctx, app)
		if err != nil {
			return nil, err
		}
		for _, binding := range bindings.Items {
			if binding.Integration.ID == integrationID && binding.AIDailyTokenLimit != nil {
				return binding.AIDailyTokenLimit, nil
			}
		}
	}
	tokens := p.supplied.dailyTokens(p.dailyCost)
	return &tokens, client.SetOutboundBindingAIBudget(ctx, app, integrationID, &tokens)
}

func (m *webAgentSuppliedModel) printCaps(out io.Writer, result webAgentResult) {
	cost := *result.DailyTokenLimit * max(m.InputMillicentsPerMTok, m.OutputMillicentsPerMTok) / 1_000_000
	_, _ = fmt.Fprintf(out, "\n%s is paid from your plan's allowance and your credit: gregale ai credit get\n", m.Name)
	_, _ = fmt.Fprintf(out, "The agent stops at %d tokens a day, which cost %s at most.\n  Change it: gregale ai app-limit set %s --app %s --daily-tokens N\n",
		*result.DailyTokenLimit, webAgentDollars(cost), result.IntegrationID, result.App)
	if result.VisitorDailyTokenLimit != nil {
		_, _ = fmt.Fprintf(out, "Each visitor stops at %d tokens a day. This one counts for every app that uses Gregale's models:\n  gregale ai policy %s --user-daily-tokens N\n",
			*result.VisitorDailyTokenLimit, result.IntegrationID)
	} else {
		_, _ = fmt.Fprintf(out, "One visitor can use all of it. Cap each, for every app that uses Gregale's models:\n  gregale ai policy %s --user-daily-tokens %s\n",
			result.IntegrationID, webAgentDefaultVisitorTokens)
	}
}

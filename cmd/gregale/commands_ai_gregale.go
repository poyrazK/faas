package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

// addAIGregaleProvider names the models Gregale supplies: no provider account
// or key, paid from the plan's allowance and prepaid credit.
const addAIGregaleProvider = "gregale"

const (
	aiModelsUsage = "usage: gregale ai models"
	aiCreditUsage = "usage: gregale ai credit [buy --amount USD]"
)

// connectGregaleModels returns the plan's integration for supplied models.
// They speak the OpenAI format, so the app gets the OpenAI SDK settings.
func (p addAIPlan) connectGregaleModels(ctx context.Context, client *api.Client) (addAIPlan, error) {
	if p.integrationID != "" || p.origin != "" || p.keyExplicit || p.name != "" {
		return p, errors.New("--provider gregale needs no key, origin, name or integration")
	}
	connection, err := client.ConnectGregaleAIModels(ctx)
	if err != nil {
		return p, fmt.Errorf("connect Gregale models: %w", err)
	}
	p.integrationID, p.provider = connection.IntegrationID, api.OutboundAIProviderOpenAI
	return p, nil
}

func cmdAIModels(args []string) int {
	fs := newFlagSet("ai models", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid ai models arguments", errors.New(aiModelsUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	models, err := client.ListGregaleAIModels(context.Background())
	if err != nil {
		return printErr("Could not list Gregale models", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(models))
	}
	if len(models.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No models are available yet")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "MODEL\tKIND\tINPUT/M\tCACHED INPUT/M\tOUTPUT/M\tCONTEXT\tMAX OUTPUT")
	for _, m := range models.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\n", m.Name, m.Kind, financialMoney(m.InputMillicentsPerMTok),
			financialMoney(m.CachedInputMillicentsPerMTok), financialMoney(m.OutputMillicentsPerMTok), m.ContextTokens, m.MaxOutputTokens)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(osStdout, "\nUse them: gregale add ai --app <slug> --provider gregale")
	return 0
}

// cmdAICredit shows the credit, or buys a pack when it is given an amount: the
// command tree runs "ai credit buy --amount 10" as "ai credit --amount 10".
func cmdAICredit(args []string) int {
	if len(args) > 0 && args[0] == "buy" {
		return cmdAICreditBuy(args[1:])
	}
	if slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(strings.TrimLeft(arg, "-"), "amount") }) {
		return cmdAICreditBuy(args)
	}
	fs := newFlagSet("ai credit", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid ai credit arguments", errors.New(aiCreditUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	credit, err := client.GetGregaleAICredit(context.Background())
	if err != nil {
		return printErr("Could not read AI credit", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(credit))
	}
	_, _ = fmt.Fprintf(osStdout, "Available: %s\n", financialMoney(credit.AvailableMillicents))
	_, _ = fmt.Fprintf(osStdout, "Monthly allowance: %s of %s used; resets %s\n", financialMoney(credit.AllowanceUsedMillicents),
		financialMoney(credit.AllowanceMillicents), credit.AllowanceResetsAt.UTC().Format("2006-01-02"))
	_, _ = fmt.Fprintf(osStdout, "Credit: %s\n", financialMoney(credit.CreditMillicents))
	if len(credit.PackCents) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Buy more: gregale ai credit buy --amount <%s>\n", creditPackChoices(credit.PackCents))
	}
	if len(credit.Entries) > 0 {
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "\nDATE\tCHANGE\tAMOUNT\tNOTE")
		for _, e := range credit.Entries {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.CreatedAt.UTC().Format("2006-01-02"), e.Kind, financialMoney(e.AmountMillicents), e.Note)
		}
		_ = tw.Flush()
	}
	return 0
}

// creditPackChoices lists pack prices as the dollar amounts --amount takes.
func creditPackChoices(packs []int64) string {
	out := make([]string, 0, len(packs))
	for _, cents := range packs {
		amount := fmt.Sprintf("%d.%02d", cents/100, cents%100)
		out = append(out, strings.TrimSuffix(amount, ".00"))
	}
	return strings.Join(out, "|")
}

func cmdAICreditBuy(args []string) int {
	fs := newFlagSet("ai credit buy", flag.ContinueOnError)
	amount := fs.String("amount", "", "pack price in US dollars")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 || *amount == "" {
		return printErr("Invalid ai credit buy arguments", errors.New(aiCreditUsage))
	}
	millicents, err := parseUSDMillicents(*amount)
	if err != nil || millicents == 0 || millicents%api.MillicentsPerCent != 0 {
		return printErr("Invalid --amount", errors.New("pass a pack price in US dollars, such as 10; gregale ai credit lists them"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	checkout, err := client.BuyGregaleAICredit(context.Background(), millicents/api.MillicentsPerCent)
	if err != nil {
		return printErr("Could not start the checkout", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(checkout))
	}
	_, _ = fmt.Fprintf(osStdout, "Pay here: %s\nThe credit is added when the payment completes; check it with gregale ai credit\n", checkout.CheckoutURL)
	return 0
}

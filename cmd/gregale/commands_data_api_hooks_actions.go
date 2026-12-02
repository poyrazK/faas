// adr: 20261129210000 — no-code change hook actions: Data API row changes
// delivered to an app webhook, filtered by table, operation and changed
// columns.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	dataAPIHooksOnUsage      = "usage: gregale data-api hooks subscribe NAME SCHEMA.TABLE [insert|update|delete ...] --webhook URL [--changed COL,...] [--where COL=VALUE ...] [--secret SECRET]"
	dataAPIHooksTestUsage    = "usage: gregale data-api hooks test NAME --webhook URL [--table SCHEMA.TABLE] [--op insert|update|delete]"
	dataAPIHooksOffUsage     = "usage: gregale data-api hooks unsubscribe NAME SCHEMA.TABLE [--webhook URL]"
	dataAPIHooksActionsUsage = "usage: gregale data-api hooks actions NAME"
)

// dataAPIHookAction is one webhook's change rules.
type dataAPIHookAction struct {
	WebhookID string                         `json:"webhook_id"`
	TargetURL string                         `json:"target_url"`
	Enabled   bool                           `json:"enabled"`
	Rules     []api.AppWebhookDataChangeRule `json:"rules"`
	// Removed is set by off when the webhook itself was deleted.
	Removed bool `json:"removed,omitempty"`
}

// dataAPIHookActionsReceipt is what on, off and actions report.
type dataAPIHookActionsReceipt struct {
	App     string              `json:"app"`
	Actions []dataAPIHookAction `json:"actions"`
	// Secret is the signing secret on is first to show, for a new webhook.
	Secret string `json:"webhook_secret,omitempty"`
	// Publishing is false when change hooks are off for the app: nothing is
	// delivered until `data-api hooks enable`.
	Publishing bool `json:"publishing"`
}

func cmdDataAPIHooksOn(args []string) int {
	fs := newFlagSet("data-api hooks subscribe", flag.ContinueOnError)
	webhook := fs.String("webhook", "", "the URL to deliver changes to (an existing webhook of the app gains the rule)")
	changed := fs.String("changed", "", "deliver updates only when one of these columns changed (comma-separated)")
	secret := fs.String("secret", "", "signing secret for a new webhook (generated when empty)")
	var where multiFlag
	fs.Var(&where, "where", "deliver only rows holding this value, COL=VALUE (repeatable)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() < 2 || !api.ValidAppSlug(fs.Arg(0)) || *webhook == "" {
		PrintUsage(os.Stderr, dataAPIHooksOnUsage, "data-api")
		return 1
	}
	when, err := dataAPIHookWhen(where)
	if err != nil {
		return printErr("Invalid --where", err)
	}
	rule := api.AppWebhookDataChangeRule{Table: fs.Arg(1), Ops: fs.Args()[2:], Changed: splitColumns(*changed), When: when}
	if err := (api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{rule}}).Validate(); err != nil {
		return printErr("Invalid change rule", errors.New(strings.TrimPrefix(err.Error(), "data_change.rules[0].")))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPIHooksOn(context.Background(), client, fs.Arg(0), *webhook, *secret, rule)
	if err != nil {
		return printErr("Could not add the change action", err)
	}
	return printDataAPIHookActions("on", receipt)
}

// dataAPIHookWhen parses COL=VALUE filters. A value that is a JSON scalar
// (a number, true, false, null or a "quoted string") keeps its type; any
// other value is a string, so status=paid needs no quotes.
func dataAPIHookWhen(items []string) (map[string]json.RawMessage, error) {
	if len(items) == 0 {
		return nil, nil
	}
	when := make(map[string]json.RawMessage, len(items))
	for _, item := range items {
		column, value, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(column) == "" {
			return nil, fmt.Errorf("%q must be COL=VALUE", item)
		}
		column = strings.TrimSpace(column)
		if _, dup := when[column]; dup {
			return nil, fmt.Errorf("%s is given twice", column)
		}
		var scalar any
		if json.Unmarshal([]byte(value), &scalar) == nil {
			switch scalar.(type) {
			case string, float64, bool, nil:
				when[column] = json.RawMessage(strings.TrimSpace(value))
				continue
			}
		}
		encoded, _ := json.Marshal(value)
		when[column] = encoded
	}
	return when, nil
}

func cmdDataAPIHooksTest(args []string) int {
	fs := newFlagSet("data-api hooks test", flag.ContinueOnError)
	webhook := fs.String("webhook", "", "the webhook's URL")
	table := fs.String("table", "", "the rule to sample (default the webhook's first)")
	op := fs.String("op", "", "the operation to sample (default the rule's first)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) || *webhook == "" {
		PrintUsage(os.Stderr, dataAPIHooksTestUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	queued, err := dataAPIHooksTest(context.Background(), client, fs.Arg(0), *webhook, api.DataAPIChangeWebhookTestRequest{Table: *table, Op: *op})
	if err != nil {
		return printErr("Could not send the test change", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(queued))
	}
	_, _ = fmt.Fprintf(osStdout, "Queued a test change for %s (delivery %s). It is marked \"test\": true.\nCheck it with `gregale webhook deliveries %s --app %s`.\n",
		queued.Destination, queued.ID, queued.WebhookID, fs.Arg(0))
	return 0
}

// dataAPIHooksTest queues a sample change for the app's webhook for a URL.
func dataAPIHooksTest(ctx context.Context, client *api.Client, slug, target string, req api.DataAPIChangeWebhookTestRequest) (api.DeliverAppEventResponse, error) {
	hooks, err := client.ListAppWebhooks(ctx, slug)
	if err != nil {
		return api.DeliverAppEventResponse{}, err
	}
	hook, ok := dataAPIWebhookFor(hooks, target)
	if !ok || hook.DataChange == nil {
		return api.DeliverAppEventResponse{}, fmt.Errorf("%s has no webhook with change rules for %s; add one with `gregale data-api hooks subscribe`", slug, target)
	}
	return client.TestAppWebhookDataChange(ctx, slug, hook.ID, req)
}

func cmdDataAPIHooksOff(args []string) int {
	fs := newFlagSet("data-api hooks unsubscribe", flag.ContinueOnError)
	webhook := fs.String("webhook", "", "only this webhook (default: every webhook with a rule for the table)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIHooksOffUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPIHooksOff(context.Background(), client, fs.Arg(0), fs.Arg(1), *webhook)
	if err != nil {
		return printErr("Could not remove the change action", err)
	}
	return printDataAPIHookActions("off", receipt)
}

func cmdDataAPIHooksActions(args []string) int {
	fs := newFlagSet("data-api hooks actions", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIHooksActionsUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	hooks, err := client.ListAppWebhooks(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not list change actions", err)
	}
	receipt := dataAPIHookActionsReceipt{App: fs.Arg(0), Actions: dataAPIHookActions(hooks), Publishing: dataAPIHooksPublishing(ctx, client, fs.Arg(0))}
	return printDataAPIHookActions("actions", receipt)
}

// dataAPIHooksOn adds the rule to the app's webhook for the URL, replacing a
// rule for the same table, or creates a webhook for row changes only.
func dataAPIHooksOn(ctx context.Context, client *api.Client, slug, target, secret string, rule api.AppWebhookDataChangeRule) (dataAPIHookActionsReceipt, error) {
	receipt := dataAPIHookActionsReceipt{App: slug}
	hooks, err := client.ListAppWebhooks(ctx, slug)
	if err != nil {
		return receipt, err
	}
	var row api.AppWebhookResponse
	if existing, ok := dataAPIWebhookFor(hooks, target); ok {
		if len(existing.EventFilter) == 0 {
			return receipt, fmt.Errorf("webhook %s receives every standard event; choose another URL, or list its events with `gregale webhook update --app %s --event ... %s` first", existing.ID, slug, existing.ID)
		}
		// The rule joins the webhook already signing with its own secret; a
		// new --secret would be silently ignored and fail verification.
		if secret != "" {
			return receipt, fmt.Errorf("webhook %s already sends to this URL with its own secret; drop --secret to add the rule, or change the secret with `gregale webhook secret rotate --app %s --secret ... %s`", existing.ID, slug, existing.ID)
		}
		rules := []api.AppWebhookDataChangeRule{rule}
		if existing.DataChange != nil {
			rules = slices.DeleteFunc(slices.Clone(existing.DataChange.Rules), func(r api.AppWebhookDataChangeRule) bool { return r.Table == rule.Table })
			rules = append(rules, rule)
		}
		if len(rules) > api.AppWebhookDataChangeRulesMax {
			return receipt, fmt.Errorf("webhook %s already has %d rules, the most one webhook holds", existing.ID, api.AppWebhookDataChangeRulesMax)
		}
		filter := existing.EventFilter
		if !slices.Contains(filter, api.DataAPIChangeWebhookEvent) {
			filter = append(slices.Clone(filter), api.DataAPIChangeWebhookEvent)
		}
		row, err = client.UpdateAppWebhook(ctx, slug, existing.ID, api.UpdateAppWebhookRequest{EventFilter: &filter, DataChange: &api.AppWebhookDataChange{Rules: rules}})
	} else {
		if secret == "" {
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				return receipt, fmt.Errorf("generate webhook secret: %w", err)
			}
			secret = base64.RawURLEncoding.EncodeToString(raw)
			receipt.Secret = secret
		}
		row, err = client.CreateAppWebhook(ctx, slug, api.CreateAppWebhookRequest{
			TargetURL: target, WebhookSecret: secret, EventFilter: []string{api.DataAPIChangeWebhookEvent},
			DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{rule}}})
	}
	if err != nil {
		return receipt, err
	}
	receipt.Actions = dataAPIHookActions([]api.AppWebhookResponse{row})
	receipt.Publishing = dataAPIHooksPublishing(ctx, client, slug)
	return receipt, nil
}

// dataAPIHooksOff removes the table's rules. A webhook left without rules
// stops receiving row changes, and one that received nothing else is
// deleted.
func dataAPIHooksOff(ctx context.Context, client *api.Client, slug, table, target string) (dataAPIHookActionsReceipt, error) {
	receipt := dataAPIHookActionsReceipt{App: slug}
	hooks, err := client.ListAppWebhooks(ctx, slug)
	if err != nil {
		return receipt, err
	}
	for _, hook := range hooks {
		if hook.DataChange == nil || target != "" && !dataAPISameTarget(hook.TargetURL, target) {
			continue
		}
		rules := slices.DeleteFunc(slices.Clone(hook.DataChange.Rules), func(r api.AppWebhookDataChangeRule) bool { return r.Table == table })
		if len(rules) == len(hook.DataChange.Rules) {
			continue
		}
		action := dataAPIHookAction{WebhookID: hook.ID, TargetURL: hook.TargetURL, Enabled: hook.Enabled, Rules: rules}
		switch {
		case len(rules) > 0:
			_, err = client.UpdateAppWebhook(ctx, slug, hook.ID, api.UpdateAppWebhookRequest{DataChange: &api.AppWebhookDataChange{Rules: rules}})
		case len(hook.EventFilter) == 1:
			err = client.DeleteAppWebhook(ctx, slug, hook.ID)
			action.Removed = true
		default:
			filter := slices.DeleteFunc(slices.Clone(hook.EventFilter), func(e string) bool { return e == api.DataAPIChangeWebhookEvent })
			_, err = client.UpdateAppWebhook(ctx, slug, hook.ID, api.UpdateAppWebhookRequest{EventFilter: &filter})
		}
		if err != nil {
			return receipt, err
		}
		receipt.Actions = append(receipt.Actions, action)
	}
	if len(receipt.Actions) == 0 {
		return receipt, fmt.Errorf("no webhook of %s has a change rule for %s", slug, table)
	}
	receipt.Publishing = dataAPIHooksPublishing(ctx, client, slug)
	return receipt, nil
}

func dataAPIHookActions(hooks []api.AppWebhookResponse) []dataAPIHookAction {
	actions := []dataAPIHookAction{}
	for _, hook := range hooks {
		if hook.DataChange != nil {
			actions = append(actions, dataAPIHookAction{WebhookID: hook.ID, TargetURL: hook.TargetURL, Enabled: hook.Enabled, Rules: hook.DataChange.Rules})
		}
	}
	return actions
}

// dataAPIWebhookFor finds the app's webhook for a URL. Responses redact
// userinfo, so the URL is compared the same way.
func dataAPIWebhookFor(hooks []api.AppWebhookResponse, target string) (api.AppWebhookResponse, bool) {
	for _, hook := range hooks {
		if dataAPISameTarget(hook.TargetURL, target) {
			return hook, true
		}
	}
	return api.AppWebhookResponse{}, false
}

func dataAPISameTarget(listed, target string) bool {
	return listed == target || listed == api.RedactURLUserinfo(target)
}

// dataAPIHooksPublishing reports whether change hooks publish for the app;
// an unreadable status counts as publishing so the hint never misleads.
func dataAPIHooksPublishing(ctx context.Context, client *api.Client, slug string) bool {
	status, err := dataAPIHooksStatus(ctx, client, slug, api.DefaultEnvScope)
	return err != nil || status.Enabled
}

func splitColumns(list string) []string {
	var out []string
	for _, column := range strings.Split(list, ",") {
		if column = strings.TrimSpace(column); column != "" {
			out = append(out, column)
		}
	}
	return out
}

func printDataAPIHookActions(verb string, receipt dataAPIHookActionsReceipt) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIHookActionsText(verb, receipt))
	return 0
}

func dataAPIHookActionsText(verb string, receipt dataAPIHookActionsReceipt) string {
	var b strings.Builder
	if len(receipt.Actions) == 0 {
		fmt.Fprintf(&b, "%s has no change actions. Add one with `gregale data-api hooks subscribe %s api.TABLE --webhook URL`.\n", receipt.App, receipt.App)
	}
	for _, action := range receipt.Actions {
		state := ""
		switch {
		case action.Removed:
			state = " (webhook removed)"
		case !action.Enabled:
			state = " (webhook disabled)"
		}
		fmt.Fprintf(&b, "%s%s\n", action.TargetURL, state)
		for _, rule := range action.Rules {
			ops := "insert, update, delete"
			if len(rule.Ops) > 0 {
				ops = strings.Join(rule.Ops, ", ")
			}
			fmt.Fprintf(&b, "  %s: %s", rule.Table, ops)
			if len(rule.Changed) > 0 {
				fmt.Fprintf(&b, " (updates changing %s)", strings.Join(rule.Changed, ", "))
			}
			if len(rule.When) > 0 {
				fmt.Fprintf(&b, " where %s", dataAPIHookWhenText(rule.When))
			}
			b.WriteString("\n")
		}
		if verb != "actions" && len(action.Rules) == 0 && !action.Removed {
			b.WriteString("  no change rules left; the webhook keeps its other events\n")
		}
	}
	if receipt.Secret != "" {
		fmt.Fprintf(&b, "Signing secret (shown once): %s\n", receipt.Secret)
	}
	if !receipt.Publishing && len(receipt.Actions) > 0 {
		fmt.Fprintf(&b, "Change hooks are off for %s, so nothing is delivered yet: hook the tables in SQL (`gregale data-api hooks export`) and run `gregale data-api hooks enable %s`.\n", receipt.App, receipt.App)
	}
	return b.String()
}

func dataAPIHookWhenText(when map[string]json.RawMessage) string {
	columns := make([]string, 0, len(when))
	for column := range when {
		columns = append(columns, column)
	}
	slices.Sort(columns)
	parts := make([]string, len(columns))
	for i, column := range columns {
		parts[i] = column + " = " + string(when[column])
	}
	return strings.Join(parts, " and ")
}

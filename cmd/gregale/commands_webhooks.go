package main

// `gregale webhooks <list|add|update|rm|deliveries|retry|rotate-secret> ...`
// (issue #476 / ADR-076). Mirrors the crons dispatcher at
// commands2.go::cmdCrons but is split into its own file because the
// surface has more subcommands (six vs four) and the retry-policy
// closed-set drift test lives next to the dispatcher that surfaces
// it. Pattern: every leaf hits apid via authedClient(); tabular
// output goes through the same fmt.Printf rows as crons so the
// column widths match what `gregale crons list` already produces.
//
// Subcommand vocab mirrors the api/openapi.yaml kebab-case:
//   list          GET    /v1/apps/{slug}/webhooks
//   add           POST   /v1/apps/{slug}/webhooks
//   update        PATCH  /v1/apps/{slug}/webhooks/{id}
//   rm            DELETE /v1/apps/{slug}/webhooks/{id}
//   deliveries    GET    /v1/apps/{slug}/webhooks/{id}/deliveries
//   retry         POST   /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry
//   rotate-secret POST   /v1/apps/{slug}/webhooks/{id}/rotate-secret

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// webhookClosedVocab is the closed retry-policy vocabulary mirrored
// from pkg/api.AllowedAppWebhookRetryPolicies. Used for the goconst
// guard (CI lint) and the local typo check before the round-trip.
var webhookClosedVocab = []string{"default", "aggressive", "none"}

var webhookDeliveryFormatVocab = []string{"json", "cloudevents"}

// webhookDeliveryStatusVocab is the closed delivery-status vocabulary
// mirrored from the migration's CHECK constraint
// (migrations/00141_app_webhook_deliveries.sql:69-71). Surfacing a
// typo locally avoids a 400 round-trip on every `webhooks
// deliveries` call.
var webhookDeliveryStatusVocab = []string{"pending", "in_flight", "succeeded", "failed", "dead"}

// strInSlice returns true if v is in the slice. Used for the
// closed-vocab guards above; mirrors the helper in commands2.go.
func strInSlice(v string, s []string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func cmdWebhooks(args []string) int {
	parent, _ := lookupCliCommand("webhooks")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale webhooks <list|add|info|update|rm|deliveries|retry|rotate-secret|account|inbound> [args]", "webhooks")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdWebhooksList(args[1:])
	case subAdd:
		return cmdWebhooksAdd(args[1:])
	case "info":
		// Tier C audit gap: GET /v1/apps/{slug}/webhooks/{id}
		// returns the single webhook row (AppWebhookResponse).
		// Surfaces the masked sealed-secret sentinel — the
		// plaintext is never returned to the customer
		// (pkg/api/webhooks.go:230-233).
		return cmdWebhookInfo(args[1:])
	case subUpdate:
		return cmdWebhooksUpdate(args[1:])
	case subRm:
		return cmdWebhooksRm(args[1:])
	case "deliveries":
		return cmdWebhookDeliveries(args[1:])
	case "retry":
		return cmdWebhookRetry(args[1:])
	case "rotate-secret":
		return cmdWebhookRotateSecret(args[1:])
	case "account":
		return cmdAccountReleaseWebhooks(args[1:])
	case "inbound":
		return cmdWebhooksInbound(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown webhooks subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "webhooks", parent, args[0])
}

func cmdWebhooksList(args []string) int {
	fs := newFlagSet("webhooks-list", flag.ContinueOnError)
	app := fs.String("app", "", appSlugFlagUsage)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// production-us hunt #4: the help advertised a bare `webhooks list` and
	// the command then demanded --app. Like every other app-scoped read, it
	// takes the slug positionally or via --app, and falls back to the linked
	// project.
	positional, err := mergeAppFlag(fs.Args(), strings.TrimSpace(*app), 1)
	if err != nil || len(positional) > 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook list [<slug>|--app <slug>]", "webhooks")
		return 1
	}
	explicit := ""
	if len(positional) == 1 {
		explicit = positional[0]
	}
	resolved, err := resolveRequiredAppSlug(explicit)
	if err != nil || resolved == "" {
		PrintUsage(os.Stderr, "usage: gregale webhook list [<slug>|--app <slug>]", "webhooks")
		return 1
	}
	slug := &resolved
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAppWebhooks(context.Background(), *slug)
	if err != nil {
		return printErr("Could not list webhooks", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out))
	}
	if len(out) == 0 {
		// An empty list printed nothing (prod hunt r63).
		_, _ = fmt.Fprintf(osStdout, "No webhooks for %s. Add one with `gregale webhook create`.\n", *slug)
		return 0
	}
	for _, w := range out {
		fmt.Printf("%-32s %-50s %-12s %-12s %s\n",
			w.ID, truncate(w.TargetURL, 50), w.RetryPolicy, w.DeliveryFormat, enabledStr(w.Enabled))
	}
	return 0
}

func cmdWebhooksAdd(args []string) int {
	fs := newFlagSet("webhooks-add", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	target := fs.String("target-url", "", "http(s) target URL (required; https recommended)")
	secret := fs.String("secret", "", "HMAC-SHA256 secret (optional; auto-minted if empty)")
	var events multiFlag
	fs.Var(&events, "event", "event name (repeat for multiple); empty = standard events; select app.health.changed explicitly")
	policy := fs.String("retry-policy", "default", "retry policy: default|aggressive|none")
	format := fs.String("delivery-format", "json", "delivery format: json|cloudevents")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *slug == "" || *target == "" {
		PrintUsage(os.Stderr, "usage: gregale webhook create --app <slug> --target-url <url> [--event <evt>]... [--retry-policy default|aggressive|none] [--delivery-format json|cloudevents] [--secret <hmac-secret>]", "webhooks")
		return 1
	}
	generatedSecret := false
	if *secret == "" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return printErr("Could not generate webhook secret", err)
		}
		*secret = base64.RawURLEncoding.EncodeToString(raw)
		generatedSecret = true
	}
	// Closed-set drift test BEFORE the round-trip — same posture as
	// the --eviction-priority check in cmdApp (PR #647). Surfaces a
	// typo locally instead of letting apid return 400 app_webhook_invalid
	// after the network call.
	if !strInSlice(*policy, webhookClosedVocab) {
		return printErr("Invalid --retry-policy", fmt.Errorf("must be one of %s; got %q", strings.Join(webhookClosedVocab, ", "), *policy))
	}
	if !strInSlice(*format, webhookDeliveryFormatVocab) {
		return printErr("Invalid --delivery-format", fmt.Errorf("must be one of %s; got %q", strings.Join(webhookDeliveryFormatVocab, ", "), *format))
	}
	for _, ev := range events {
		if !validAppWebhookEvent(ev) {
			return printErr("Invalid --event", fmt.Errorf("unknown event %q (allowed: %s)", ev, strings.Join(webhookEventVocab, ", ")))
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	req := api.CreateAppWebhookRequest{
		TargetURL:      *target,
		EventFilter:    events,
		RetryPolicy:    *policy,
		DeliveryFormat: *format,
	}
	req.WebhookSecret = *secret
	out, err := client.CreateAppWebhook(context.Background(), *slug, req)
	if err != nil {
		return printErr("Could not create webhook", err)
	}
	if jsonOutput {
		if generatedSecret {
			return jsonOut(writeJSON(struct {
				api.AppWebhookResponse
				WebhookSecret string `json:"webhook_secret"`
			}{AppWebhookResponse: out, WebhookSecret: *secret}))
		}
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Webhook subscribed: %s -> %s", out.ID, out.TargetURL)
	if generatedSecret {
		PrintProgress(osStdout, "Signing secret (shown ONCE): %s", *secret)
	}
	warnWebhookTargetRequiresKey(client, out.TargetURL)
	return 0
}

// warnWebhookTargetRequiresKey notes when the target is one of the caller's
// own apps that demands an API key: deliveries carry no key, so every one
// died with 401 and the ledger said only "non-retryable status" (prod hunt
// r45). Best effort; custom domains are not resolved.
func warnWebhookTargetRequiresKey(client *Client, target string) {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" {
		return
	}
	host := strings.ToLower(u.Hostname())
	slug, _, _ := strings.Cut(host, ".")
	app, err := client.GetApp(context.Background(), slug)
	if err != nil || !app.RequireAuthn {
		return
	}
	for _, own := range []string{app.URL, app.CanonicalURL} {
		if o, err := url.Parse(own); err == nil && strings.EqualFold(o.Hostname(), host) {
			PrintWarn(osStderr, "%s is your app %s, which requires an API key; deliveries carry none and will fail with 401. Serve it without one: gregale app %s --no-require-authn", target, app.Slug, app.Slug)
			return
		}
	}
}

func cmdWebhooksUpdate(args []string) int {
	fs := newFlagSet("webhooks-update", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	target := fs.String("target-url", "", "new target URL")
	policy := fs.String("retry-policy", "", "new retry policy (default|aggressive|none)")
	format := fs.String("delivery-format", "", "new delivery format (json|cloudevents)")
	enable := fs.Bool("enable", false, "enable")
	disable := fs.Bool("disable", false, "disable")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || len(fs.Args()) != 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook update --app <slug> <id> [--target-url X] [--retry-policy X] [--delivery-format X] [--enable|--disable]", "webhooks")
		return 1
	}
	id := fs.Args()[0]
	if *enable && *disable {
		return printErr("Invalid flags", fmt.Errorf("--enable and --disable are mutually exclusive"))
	}
	if *policy != "" && !strInSlice(*policy, webhookClosedVocab) {
		return printErr("Invalid --retry-policy", fmt.Errorf("must be one of %s; got %q", strings.Join(webhookClosedVocab, ", "), *policy))
	}
	if *format != "" && !strInSlice(*format, webhookDeliveryFormatVocab) {
		return printErr("Invalid --delivery-format", fmt.Errorf("must be one of %s; got %q", strings.Join(webhookDeliveryFormatVocab, ", "), *format))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	req := api.UpdateAppWebhookRequest{}
	if *target != "" {
		t := *target
		req.TargetURL = &t
	}
	if *policy != "" {
		p := *policy
		req.RetryPolicy = &p
	}
	if *format != "" {
		f := *format
		req.DeliveryFormat = &f
	}
	if *enable {
		t := true
		req.Enabled = &t
	} else if *disable {
		f := false
		req.Enabled = &f
	}
	out, err := client.UpdateAppWebhook(context.Background(), *slug, id, req)
	if err != nil {
		return printErr("Could not update webhook", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Updated webhook %s", out.ID)
	return 0
}

func cmdWebhooksRm(args []string) int {
	fs := newFlagSet("webhooks-rm", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	// rm never prompts; --yes is accepted so scripts can pass the confirmation
	// flag every other rm takes. It failed with "unknown flag --yes" (Hunt 12).
	fs.Bool("yes", false, "accepted for consistency; rm does not prompt")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || len(fs.Args()) != 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook delete --app <slug> <id> [--yes]", "webhooks")
		return 1
	}
	id := fs.Args()[0]
	if !webhookIDPattern.MatchString(id) {
		return printErr("Invalid webhook id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAppWebhook(context.Background(), *slug, id); err != nil {
		return printErr("Could not delete webhook", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "removed": true}))
	}
	PrintOK(osStdout, "Removed")
	return 0
}

func cmdWebhookDeliveries(args []string) int {
	fs := newFlagSet("webhooks-deliveries", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	status := fs.String("status", "", "filter by status (pending|in_flight|succeeded|failed|dead)")
	pageSize := fs.Int("page-size", 50, "page size (1..100)")
	pageToken := fs.String("page-token", "", "opaque cursor from previous call")
	fs.StringVar(pageToken, "cursor", "", "alias for --page-token")
	fs.IntVar(pageSize, "limit", 50, "alias for --page-size (1..100)")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || len(fs.Args()) != 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook deliveries --app <slug> <id> [--status X] [--limit N] [--cursor T] [--all]", "webhooks")
		return 1
	}
	id := fs.Args()[0]
	if *status != "" && !strInSlice(*status, webhookDeliveryStatusVocab) {
		return printErr("Invalid --status", fmt.Errorf("must be one of %s; got %q", strings.Join(webhookDeliveryStatusVocab, ", "), *status))
	}
	if *pageSize < 1 || *pageSize > 100 {
		return printErr("Invalid --page-size", fmt.Errorf("must be in [1,100]; got %d", *pageSize))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	items, next, err := collectListPages(context.Background(), *pageToken, *all, func(ctx context.Context, cursor string) ([]api.AppWebhookDeliveryResponse, string, error) {
		page, err := client.ListAppWebhookDeliveries(ctx, *slug, id, api.ListAppWebhookDeliveriesOptions{
			Status: *status, PageSize: *pageSize, PageToken: cursor,
		})
		return page.Deliveries, page.NextToken, err
	})
	out := api.AppWebhookDeliveryListResponse{Deliveries: items, NextToken: next}
	if err != nil {
		return printErr("Could not list webhook deliveries", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.AppWebhookDeliveryListResponse
			NextCursor string `json:"next_cursor,omitempty"`
		}{out, next}))
	}
	for _, d := range out.Deliveries {
		_, _ = fmt.Fprintf(osStdout, "%-32s %-10s attempt=%-2d status=%-10s code=%-4d %s\n",
			d.ID, d.Event, d.Attempt, d.Status,
			d.LastResponseCode, truncate(d.LastError, 60))
	}
	if out.NextToken != "" {
		_, _ = fmt.Fprintf(osStderr, "next page: --cursor %s\n", out.NextToken)
	}
	return 0
}

// cmdWebhookInfo fetches GET /v1/apps/{slug}/webhooks/{id} and
// renders the row. The plaintext secret is NEVER returned by the
// server (pkg/api/webhooks.go:230-233) — only the masked
// WebhookSecretSealedMasked sentinel is shown.
func cmdWebhookInfo(args []string) int {
	fs := newFlagSet("webhooks-info", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook get --app <slug> <webhook-id>", "webhooks")
		return 1
	}
	id := fs.Arg(0)
	if !webhookIDPattern.MatchString(id) {
		return printErr("Invalid webhook id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	w, err := client.GetAppWebhook(context.Background(), *slug, id)
	if err != nil {
		return printErr("Fetch failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(w))
	}
	fmt.Printf("id:         %s\n", w.ID)
	fmt.Printf("app_id:     %s\n", w.AppID)
	fmt.Printf("target_url: %s\n", w.TargetURL)
	fmt.Printf("secret:     %s (plaintext never returned)\n", w.WebhookSecretSealedMasked)
	fmt.Printf("events:     %s\n", strings.Join(w.EventFilter, ","))
	fmt.Printf("retry:      %s\n", w.RetryPolicy)
	fmt.Printf("enabled:    %t\n", w.Enabled)
	fmt.Printf("created_at: %s\n", w.CreatedAt)
	fmt.Printf("updated_at: %s\n", w.UpdatedAt)
	return 0
}

func cmdWebhookRetry(args []string) int {
	fs := newFlagSet("webhooks-retry", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || len(fs.Args()) != 2 {
		PrintUsage(os.Stderr, "usage: gregale webhook retry --app <slug> <webhook-id> <delivery-id>", "webhooks")
		return 1
	}
	webhookID, deliveryID := fs.Args()[0], fs.Args()[1]
	if !webhookIDPattern.MatchString(webhookID) {
		return printErr("Invalid webhook id", fmt.Errorf("must be a 32-hex-char UUID; got %q", webhookID))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.RetryAppWebhookDelivery(context.Background(), *slug, webhookID, deliveryID)
	if err != nil {
		return printErr("Retry failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Queued for retry: delivery=%s status=%s next_attempt_at=%s",
		out.Delivery.ID, out.Delivery.Status, out.Delivery.NextAttemptAt)
	return 0
}

// cmdWebhookRotateSecret installs a caller-supplied replacement. Reading from
// stdin keeps the value out of shell history; the API response stays masked.
func cmdWebhookRotateSecret(args []string) int {
	fs := newFlagSet("webhooks-rotate-secret", flag.ContinueOnError)
	slug := fs.String("app", "", "app slug (required)")
	secret := fs.String("secret", "", "replacement HMAC-SHA256 secret")
	fromStdin := fs.Bool("from-stdin", false, "read the replacement secret from stdin (one line)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *slug == "" || len(fs.Args()) != 1 {
		PrintUsage(os.Stderr, "usage: gregale webhook secret rotate --app <slug> (--secret <value>|--from-stdin) <webhook-id>", "webhooks")
		return 1
	}
	id := fs.Args()[0]
	if !webhookIDPattern.MatchString(id) {
		return printErr("Invalid webhook id", fmt.Errorf("must be a 32-hex-char UUID; got %q", id))
	}
	if *fromStdin && *secret != "" {
		return printErr("Invalid flags", fmt.Errorf("--secret and --from-stdin are mutually exclusive"))
	}
	if *fromStdin {
		scanner := bufio.NewScanner(io.LimitReader(osStdin, int64(api.AppWebhookSecretMaxBytes)+2))
		if scanner.Scan() {
			*secret = strings.TrimSpace(scanner.Text())
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			return printErr("Could not read secret", err)
		}
	}
	if *secret == "" {
		return printErr("Missing secret", fmt.Errorf("--secret or --from-stdin is required"))
	}
	if len(*secret) > api.AppWebhookSecretMaxBytes {
		return printErr("Invalid secret", fmt.Errorf("secret exceeds %d bytes", api.AppWebhookSecretMaxBytes))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.RotateAppWebhookSecret(context.Background(), *slug, id, api.RotateAppWebhookSecretRequest{WebhookSecret: *secret})
	if err != nil {
		return printErr("Rotate failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "Webhook %s signing secret updated at %s (sealed=%s)", id, out.RotatedAt, out.WebhookSecretSealedMasked)
	return 0
}

// webhookIDPattern matches the 32-hex shape apid uses for webhook
// ids. Same convention as deploymentIDPattern / cronIDPattern.
var webhookIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$|^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// validAppWebhookEvents is the producer-backed vocabulary accepted by the
// --event flag. The delivery ledger retains historical values, while new
// subscriptions expose only events that the running platform can emit.
var validAppWebhookEvents = map[string]struct{}{
	api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook: {},

	api.ReleaseEventLossWebhookEvent:   {},
	"realtime.notification.sent":       {},
	"realtime.notification.failed":     {},
	"realtime.notification.expired":    {},
	"realtime.notification.cancelled":  {},
	"realtime.notification.superseded": {},

	"realtime.message.read":                          {},
	"realtime.inbox.fallback_required":               {},
	"realtime.inbox.acknowledged":                    {},
	"realtime.inbox.gap":                             {},
	"app.parked":                                     {},
	"app.woken":                                      {},
	"deployment.live":                                {},
	"deployment.failed":                              {},
	"rollout.completed":                              {},
	"rollout.aborted":                                {},
	"job.finished":                                   {},
	api.PostgresBackupFirstRunWebhookEvent:           {},
	api.PostgresBackupFirstRunOverdueWebhookEvent:    {},
	api.PostgresPromotionQueryRegressionWebhookEvent: {},
	"usage_statement.finalized":                      {},
	"consumer.usage_threshold":                       {},
	"outbound.ai_budget.threshold":                   {},
	"outbound.ai_quality.drift":                      {},
	"app.health.changed":                             {},
}

var webhookEventVocab = []string{
	"realtime.message.read",
	"realtime.inbox.acknowledged", "realtime.inbox.gap", "realtime.inbox.fallback_required",
	"app.parked", "app.woken", "deployment.live", "deployment.failed",
	"app.health.changed",
	api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook,
	"rollout.completed", "rollout.aborted", "job.finished", "usage_statement.finalized",
	api.PostgresBackupFirstRunWebhookEvent,
	api.PostgresBackupFirstRunOverdueWebhookEvent,
	api.PostgresPromotionQueryRegressionWebhookEvent,
	"consumer.usage_threshold", "outbound.ai_budget.threshold", "outbound.ai_quality.drift",
}

func validAppWebhookEvent(s string) bool {
	_, ok := validAppWebhookEvents[s]
	return ok
}

func enabledStr(b bool) string {
	if b {
		return "enabled"
	}
	return "disabled"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// multiFlag is a flag.Value that accumulates repeated occurrences.
// Mirrors the same pattern in cmd/gregale/commands2.go's flag.Var
// usage for crons; lets `--event app.parked --event app.woken`
// build a 2-element slice without quoting tricks. Empty values are
// skipped so callers can omit the flag entirely.
type multiFlag []string

func (m *multiFlag) String() string {
	if m == nil {
		return ""
	}
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(v string) error {
	if v == "" {
		return nil
	}
	*m = append(*m, v)
	return nil
}

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	cacheRefreshUsage        = "usage: gregale edge cache refresh [<slug>] (--path PATH ... | --rule ID ...) [--expect-release ID] [--wait DURATION]"
	cacheRefreshDefaultWait  = 2 * time.Minute
	cacheRefreshPollInterval = 2 * time.Second
)

type cacheRefreshOptions struct {
	slug, receiptID, idempotencyKey string
	paths, ruleIDs                  []string
	wait                            time.Duration
	request                         api.CacheRefreshRequest
}

func parseCacheRefreshOptions(args []string) (cacheRefreshOptions, error) {
	var o cacheRefreshOptions
	fs := newFlagSet("cache refresh", flag.ContinueOnError)
	fs.StringVar(&o.slug, "app", "", "app slug (defaults to linked project context)")
	fs.Func("path", "exact public GET path (repeat)", func(path string) error {
		o.paths = append(o.paths, path)
		return nil
	})
	fs.Func("rule", "cache rule ID (repeat when publishing)", func(id string) error {
		o.ruleIDs = append(o.ruleIDs, id)
		return nil
	})
	fs.StringVar(&o.request.Host, "host", "", "verified hostname")
	fs.StringVar(&o.request.ExpectedReleaseID, "expect-release", "", "expected X-Content-Version response header")
	fs.BoolVar(&o.request.RetainPrevious, "retain-previous", false, "keep an eligible previous verified snapshot for undo")
	fs.BoolVar(&o.request.AllowWake, "allow-wake", false, "allow the refresh to wake a parked app")
	fs.DurationVar(&o.wait, "wait", cacheRefreshDefaultWait, "maximum time to wait for gateway confirmation (0 to return immediately)")
	fs.StringVar(&o.idempotencyKey, "idempotency-key", "", "key to reuse when retrying a submission")
	fs.StringVar(&o.receiptID, "receipt", "", "read or resume a receipt using its rule ID")
	if err := parseInterspersed(fs, args); err != nil {
		return o, err
	}
	slug, rest := peelLeadingSlug(fs.Args())
	if len(rest) != 0 {
		return o, errors.New(cacheRefreshUsage)
	}
	if err := mergeLeadingSlug(&o.slug, slug); err != nil {
		return o, err
	}
	var err error
	o.slug, err = resolveAppFlagOrContext(strings.TrimSpace(o.slug))
	if err != nil {
		return o, fmt.Errorf("resolve app: %w", err)
	}
	if !validCLISlug(o.slug) || o.wait < 0 {
		return o, errors.New("provide a valid app slug and a nonnegative --wait duration")
	}
	for i, id := range o.ruleIDs {
		if !validCacheRefreshRuleID(id) {
			return o, fmt.Errorf("cache rule ID %q must have 32 hexadecimal characters", id)
		}
		o.ruleIDs[i] = strings.ToLower(id)
	}
	if flagWasSet(fs, "receipt") {
		id, err := uuid.Parse(o.receiptID)
		if err != nil || id == uuid.Nil {
			return o, errors.New("--receipt must be a receipt UUID")
		}
		if len(o.ruleIDs) != 1 || len(o.paths) != 0 || flagWasSet(fs, "host") || flagWasSet(fs, "expect-release") ||
			flagWasSet(fs, "retain-previous") || flagWasSet(fs, "allow-wake") || flagWasSet(fs, "idempotency-key") {
			return o, errors.New("use --receipt with one --rule and optional --wait")
		}
		o.receiptID = id.String()
		return o, nil
	}
	count := len(o.paths) + len(o.ruleIDs)
	if count == 0 || count > api.CacheRefreshMaxRoutes || len(o.paths) > 0 && len(o.ruleIDs) > 0 {
		return o, fmt.Errorf("select one to %d routes with either --path or --rule", api.CacheRefreshMaxRoutes)
	}
	for i, path := range o.paths {
		u, err := url.ParseRequestURI(path)
		if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
			strings.ContainsAny(path, "*?[]\\#%") || len(path) > api.CachePurgeGlobMaxBytes ||
			u.EscapedPath() != path || api.NormalizeEdgeRequestPath(path) != path {
			return o, fmt.Errorf("%q must be a normalized exact GET path", path)
		}
		if slices.Contains(o.paths[:i], path) {
			return o, fmt.Errorf("duplicate path %q", path)
		}
	}
	for i, id := range o.ruleIDs {
		if slices.Contains(o.ruleIDs[:i], id) {
			return o, fmt.Errorf("duplicate cache rule ID %s", id)
		}
	}
	if (flagWasSet(fs, "expect-release") || o.request.RetainPrevious) && !api.ValidCacheRefreshReleaseID(o.request.ExpectedReleaseID) {
		return o, errors.New("--expect-release must contain 1 to 128 visible ASCII characters without spaces or commas")
	}
	if flagWasSet(fs, "idempotency-key") {
		key := o.idempotencyKey
		if strings.TrimSpace(key) != key || key == "" || len(key) > 255 || strings.ContainsAny(key, "\r\n\x00") {
			return o, errors.New("--idempotency-key must be nonempty, at most 255 bytes, and contain no surrounding whitespace or line breaks")
		}
	}
	o.request.Host = strings.ToLower(strings.TrimSpace(o.request.Host))
	return o, nil
}

func cmdCacheRefresh(args []string) int {
	o, err := parseCacheRefreshOptions(args)
	if err != nil {
		return printErr("Invalid cache refresh options", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.receiptID != "" {
		return runCacheRefreshWait(ctx, client, o, nil)
	}
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if len(o.paths) != 0 {
		if err := resolveCacheRefreshRules(setup, client, &o); err != nil {
			return printErr("Could not select cache rules", err)
		}
	}
	o.request.AdditionalRuleIDs = o.ruleIDs[1:]
	key := cacheRefreshIdempotencyKey(o)
	accepted, err := client.CreateCacheRefresh(setup, o.slug, o.ruleIDs[0], o.request, key)
	if err != nil {
		if isTransportError(err) && o.idempotencyKey == "" && o.request.ExpectedReleaseID == "" {
			return printErr("Could not submit cache refresh", fmt.Errorf("%w. To retry the same submission, pass --idempotency-key %s", err, key))
		}
		return printErr("Could not submit cache refresh", err)
	}
	id, err := uuid.Parse(accepted.ID)
	if err != nil || id == uuid.Nil {
		return printErr("Could not read cache refresh acceptance", errors.New("the server did not return a receipt UUID"))
	}
	if o.request.ExpectedReleaseID != "" && accepted.ExpectedReleaseID != o.request.ExpectedReleaseID {
		return printErr("Could not verify cache refresh receipt", errors.New("the acceptance did not identify the expected release"))
	}
	accepted.ID = id.String()
	o.receiptID = id.String()
	cancel()
	if o.wait == 0 {
		return printCacheRefreshReceipt(o.ruleIDs[0], accepted)
	}
	return runCacheRefreshWait(ctx, client, o, &accepted)
}

func resolveCacheRefreshRules(ctx context.Context, client *api.Client, o *cacheRefreshOptions) error {
	if o.request.Host == "" {
		app, err := client.GetApp(ctx, o.slug)
		if err != nil {
			return err
		}
		platformURL, err := url.Parse(app.URL)
		if err != nil || platformURL.Hostname() == "" {
			return errors.New("could not determine the app's Gregale hostname. Pass --host")
		}
		o.request.Host = strings.ToLower(platformURL.Hostname())
	}
	rules, err := client.ListEdgeRulesForApp(ctx, o.slug)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, path := range o.paths {
		var matches []string
		for _, rule := range rules {
			if rule.MatchPath == path && api.EdgeRuleHostMatches(rule.MatchHost, o.request.Host) &&
				cacheRefreshRuleEligible(rule, now) {
				matches = append(matches, rule.ID)
			}
		}
		switch len(matches) {
		case 0:
			return fmt.Errorf("no eligible cache rule for %q on %s", path, o.request.Host)
		case 1:
			if !validCacheRefreshRuleID(matches[0]) {
				return fmt.Errorf("the cache rule for %q has an invalid ID", path)
			}
			o.ruleIDs = append(o.ruleIDs, strings.ToLower(matches[0]))
		default:
			return fmt.Errorf("multiple eligible cache rules for %q on %s (%s). Select the entire group with --rule", path, o.request.Host, strings.Join(matches, ", "))
		}
	}
	return nil
}

func validCacheRefreshRuleID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 32 && err == nil
}

func cacheRefreshRuleEligible(rule api.EdgeRuleResponse, now time.Time) bool {
	if rule.Kind != "cache" || !rule.Enabled || rule.Mode == api.EdgeRuleModeLog || rule.Expired ||
		rule.ExpiresAt != nil && !rule.ExpiresAt.After(now) || rule.Match != nil || len(rule.MatchHeaders) != 0 ||
		len(rule.MatchMethods) != 0 && !slices.Contains(rule.MatchMethods, http.MethodGet) {
		return false
	}
	var wire struct {
		api.EdgeRuleCacheAction
		Cache *api.EdgeRuleCacheAction `json:"cache"`
	}
	if json.Unmarshal(rule.Action, &wire) != nil {
		return false
	}
	action := wire.EdgeRuleCacheAction
	if wire.Cache != nil {
		action = *wire.Cache
	}
	return action.MaxAgeSeconds > 0 && len(action.VaryOn) == 0 &&
		(len(action.Methods) == 0 || slices.Contains(action.Methods, http.MethodGet))
}

func cacheRefreshIdempotencyKey(o cacheRefreshOptions) string {
	if o.idempotencyKey != "" {
		return o.idempotencyKey
	}
	if o.request.ExpectedReleaseID == "" {
		return uuid.NewString()
	}
	intent := fmt.Sprintf("%q %q %q %q %t %t", o.slug, o.request.Host, o.ruleIDs,
		o.request.ExpectedReleaseID, o.request.RetainPrevious, o.request.AllowWake)
	return fmt.Sprintf("cache-refresh-%x", sha256.Sum256([]byte(intent)))
}

func runCacheRefreshWait(ctx context.Context, client *api.Client, o cacheRefreshOptions, last *api.CacheRefreshReceipt) int {
	timeout := o.wait
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ruleID := o.ruleIDs[0]
	for ctx.Err() == nil {
		receipt, err := client.GetCacheRefresh(ctx, o.slug, ruleID, o.receiptID)
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			if receipt.ID != o.receiptID || o.request.ExpectedReleaseID != "" && receipt.ExpectedReleaseID != o.request.ExpectedReleaseID {
				return printErr("Could not verify cache refresh receipt", errors.New("the response did not match the requested receipt or release"))
			}
			last = &receipt
			switch receipt.State {
			case "active":
				if receipt.ConfirmedAt == nil || receipt.ConfirmedAt.IsZero() {
					return printErr("Could not verify cache refresh receipt", errors.New("the active receipt is missing gateway confirmation"))
				}
				return printCacheRefreshReceipt(ruleID, receipt)
			case "failed":
				if code := printCacheRefreshReceipt(ruleID, receipt); code != 0 {
					return code
				}
				return printErr("Cache refresh failed", cacheRefreshFailure(receipt))
			case "queued", "waiting_for_app", "refreshing", "publishing":
				if o.wait == 0 {
					return printCacheRefreshReceipt(ruleID, receipt)
				}
			default:
				return printErr("Could not verify cache refresh receipt", fmt.Errorf("unexpected state %q", receipt.State))
			}
		} else if o.wait == 0 || inspectWatchPermanentError(err) {
			return printErr("Could not read cache refresh receipt", err)
		}
		timer := time.NewTimer(cacheRefreshPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	if last != nil {
		if code := printCacheRefreshReceipt(ruleID, *last); code != 0 {
			return code
		}
	}
	title, code := "Cache refresh wait timed out", 124
	if errors.Is(ctx.Err(), context.Canceled) {
		title, code = "Cache refresh wait interrupted", 130
	}
	resume := fmt.Sprintf("gregale edge cache refresh %s --rule %s --receipt %s --wait %s",
		o.slug, ruleID, o.receiptID, timeout)
	return printErr(title, &exitErr{code: code, msg: fmt.Sprintf("Receipt %s. Resume with %s", o.receiptID, resume)})
}

func cacheRefreshFailure(receipt api.CacheRefreshReceipt) error {
	if receipt.Reason == "release_version_mismatch" {
		return fmt.Errorf("route %q returned release %q, expected %q", receipt.FailedPath, receipt.ObservedReleaseID, receipt.ExpectedReleaseID)
	}
	if receipt.FailedPath != "" {
		return fmt.Errorf("receipt %s failed on route %q (%s)", receipt.ID, receipt.FailedPath, receipt.Reason)
	}
	return fmt.Errorf("receipt %s failed (%s)", receipt.ID, receipt.Reason)
}

func printCacheRefreshReceipt(ruleID string, receipt api.CacheRefreshReceipt) int {
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.CacheRefreshReceipt
			RuleID string `json:"rule_id"`
		}{receipt, ruleID}))
	}
	paths := receipt.Paths
	if len(paths) == 0 {
		paths = []string{receipt.Path}
	}
	_, err := fmt.Fprintf(osStdout, "Cache refresh %s for %s %s (receipt %s, rule %s)\n",
		receipt.State, receipt.Host, strings.Join(paths, ", "), receipt.ID, ruleID)
	if err != nil {
		return printErr("Could not write cache refresh receipt", err)
	}
	if receipt.State == "active" {
		if receipt.ExpectedReleaseID != "" {
			_, _ = fmt.Fprintf(osStdout, "Release %q confirmed across serving gateways.\n", receipt.ExpectedReleaseID)
		} else {
			_, _ = fmt.Fprintln(osStdout, "Confirmed across serving gateways.")
		}
	}
	return 0
}

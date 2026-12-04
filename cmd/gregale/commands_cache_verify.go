package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	cacheVerifyUsage          = "usage: gregale edge cache verify [<slug>] --rule ID --receipt UUID [--min-fresh-for DURATION] [--wait DURATION] [--json]"
	cacheVerifyRetryInterval  = 2 * time.Second
	cacheVerifyRequestTimeout = 40 * time.Second

	cacheVerifyMismatchExit        = 10
	cacheVerifyIncompleteExit      = 11
	cacheVerifyFreshnessFailedExit = 12

	cacheVerified              = "verified"
	cacheVerifyMismatch        = "mismatch"
	cacheVerifyIncomplete      = "incomplete"
	cacheVerifyFreshnessFailed = "freshness_failed"
)

type cacheVerifyReport struct {
	Status                 string             `json:"status"`
	RuleID                 string             `json:"rule_id"`
	ReceiptID              string             `json:"receipt_id"`
	Host                   string             `json:"host,omitempty"`
	ExpectedContentVersion string             `json:"expected_content_version,omitempty"`
	MinFreshForSeconds     int64              `json:"min_fresh_for_seconds,omitempty"`
	Attempts               int                `json:"attempts"`
	TimedOut               bool               `json:"timed_out,omitempty"`
	CheckedAt              *time.Time         `json:"checked_at,omitempty"`
	Routes                 []cacheVerifyRoute `json:"routes"`
	Detail                 string             `json:"detail,omitempty"`
}

type cacheVerifyRoute struct {
	Path     string               `json:"path"`
	Status   string               `json:"status"`
	Gateways []cacheVerifyGateway `json:"gateways"`
	Detail   string               `json:"detail,omitempty"`
}

type cacheVerifyGateway struct {
	api.CacheSavedCheckGatewayResult
	Status string `json:"status"`
}

func cmdCacheVerify(args []string) int {
	fs := newFlagSet("cache verify", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project context)")
	rule := fs.String("rule", "", "cache rule UUID from the receipt")
	receipt := fs.String("receipt", "", "confirmed cache refresh receipt ID")
	minFreshFor := fs.Duration("min-fresh-for", 0, "minimum remaining freshness on every gateway")
	wait := fs.Duration("wait", 0, "time to retry temporary gateway failures (0 for one check)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *wait < 0 {
		return printErr("Invalid cache verify options", errors.New("--wait must be a nonnegative duration"))
	}
	var minFreshForSeconds int64
	if flagWasSet(fs, "min-fresh-for") {
		if *minFreshFor <= 0 {
			return printErr("Invalid cache verify options", errors.New("--min-fresh-for must be a positive duration"))
		}
		// Gateway observations report whole seconds. Round the requirement
		// up so a fractional threshold cannot pass with less time remaining.
		minFreshForSeconds = int64((*minFreshFor-1)/time.Second + 1)
	}
	slugArg, rest := peelLeadingSlug(fs.Args())
	if len(rest) != 0 {
		return printErr("Invalid cache verify options", errors.New(cacheVerifyUsage))
	}
	if err := mergeLeadingSlug(app, slugArg); err != nil {
		return printErr("Invalid cache verify options", err)
	}
	ruleID, err := uuid.Parse(*rule)
	if err != nil || ruleID == uuid.Nil || (len(*rule) != 32 && len(*rule) != 36) {
		return printErr("Invalid cache verify options", errors.New("--rule must be a cache rule UUID"))
	}
	id, err := uuid.Parse(*receipt)
	if err != nil || id == uuid.Nil {
		return printErr("Invalid cache verify options", errors.New("--receipt must be a receipt UUID"))
	}
	slug, err := resolveAppFlagOrContext(strings.TrimSpace(*app))
	if err != nil {
		return printErr("Could not resolve app slug", err)
	}
	if !validCLISlug(slug) {
		return printErr("Invalid cache verify options", errors.New("provide a valid app slug"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report := cacheVerifyReport{
		Status: cacheVerifyIncomplete, RuleID: strings.ToLower(*rule), ReceiptID: id.String(),
		MinFreshForSeconds: minFreshForSeconds, Routes: []cacheVerifyRoute{},
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, cacheVerifyRequestTimeout)
	saved, err := client.GetCacheRefresh(setupCtx, slug, report.RuleID, report.ReceiptID)
	cancelSetup()
	if err != nil {
		return printErr("Could not read cache refresh receipt", err)
	}
	// The lookup already checks membership. A group receipt reports its
	// primary rule ID even when the lookup used another member's ID.
	savedRuleID, savedRuleErr := uuid.Parse(saved.RuleID)
	if saved.ID != report.ReceiptID ||
		(saved.RuleID != "" && (savedRuleErr != nil || (len(saved.Paths) <= 1 && savedRuleID != ruleID))) {
		report.Detail = "The API returned a different cache refresh receipt."
		return writeCacheVerifyReport(report)
	}
	report.Host, report.ExpectedContentVersion = saved.Host, saved.ExpectedReleaseID
	if saved.State != "active" || saved.ConfirmedAt == nil || saved.ConfirmedAt.IsZero() ||
		!api.ValidCacheRefreshReleaseID(saved.ExpectedReleaseID) {
		report.Detail = "Choose a confirmed cache refresh receipt with a verified content version."
		return writeCacheVerifyReport(report)
	}
	paths := saved.Paths
	if len(paths) == 0 {
		paths = []string{saved.Path}
	}
	expectedPaths := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		expectedPaths[path] = struct{}{}
	}
	_, hasPrimary := expectedPaths[saved.Path]
	_, hasEmpty := expectedPaths[""]
	if saved.Host == "" || !hasPrimary || hasEmpty || len(paths) != len(expectedPaths) || len(paths) > api.CacheRefreshMaxRoutes {
		report.Detail = "The receipt has invalid host or route metadata."
		return writeCacheVerifyReport(report)
	}

	recheckTimeout := *wait
	if recheckTimeout == 0 {
		recheckTimeout = cacheVerifyRequestTimeout
	}
	recheckCtx, cancelRecheck := context.WithTimeout(ctx, recheckTimeout)
	defer cancelRecheck()
	return runCacheVerifyRechecks(recheckCtx, client, slug, saved, expectedPaths, report, *wait > 0)
}

func runCacheVerifyRechecks(ctx context.Context, client *api.Client, slug string, saved api.CacheRefreshReceipt, expectedPaths map[string]struct{}, report cacheVerifyReport, wait bool) int {
	for ctx.Err() == nil {
		report.Attempts++
		observation, err := recheckCacheVerifyReceipt(ctx, client, slug, report.RuleID, saved, len(expectedPaths) > 1)
		var retryable bool
		var apiErr *api.APIError
		errors.As(err, &apiErr)
		switch {
		case err == nil:
			retryable = report.applyObservation(observation, expectedPaths)
		case apiErr != nil && apiErr.Problem.Code == api.CodeCapacity && apiErr.Problem.Detail != "":
			report.Detail = apiErr.Problem.Detail
			retryable = true
		case errors.Is(err, context.DeadlineExceeded),
			apiErr != nil && apiErr.Problem.Code == api.CodeCapacity,
			wait && (apiErr == nil || apiErr.Problem.Status != http.StatusTooManyRequests) && api.TransientReadError(err):
			if report.Detail == "" {
				report.Detail = "The gateway recheck was unavailable. Try again."
			}
			retryable = true
		default:
			return printErr("Could not recheck cached release", err)
		}
		if !wait || !retryable {
			return writeCacheVerifyReport(report)
		}
		timer := time.NewTimer(cacheVerifyRetryDelay(apiErr))
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return printErr("Cache verification interrupted", ctx.Err())
	}
	report.TimedOut = wait
	return writeCacheVerifyReport(report)
}

func cacheVerifyRetryDelay(err *api.APIError) time.Duration {
	if err == nil {
		return cacheVerifyRetryInterval
	}
	var delay time.Duration
	if seconds := err.Problem.RetryAfterSeconds; seconds != nil && *seconds > 0 {
		delay = time.Duration(min(*seconds, int64((1<<63-1)/time.Second))) * time.Second
	}
	for _, value := range err.Problem.HasHeader("Retry-After") {
		if at, parseErr := http.ParseTime(strings.TrimSpace(value)); parseErr == nil {
			delay = max(delay, time.Until(at))
		}
	}
	if delay > 0 {
		return delay
	}
	return cacheVerifyRetryInterval
}

// applyObservation replaces the report's gateway results with one recheck.
// It returns true when all of the remaining gaps can be retried.
func (report *cacheVerifyReport) applyObservation(observation api.CacheRefreshGroupRecheckResult, expectedPaths map[string]struct{}) bool {
	report.Status, report.Detail, report.CheckedAt = cacheVerifyIncomplete, "", nil
	report.Routes = report.Routes[:0]
	if observation.ReceiptID != report.ReceiptID || observation.Host != report.Host ||
		observation.ExpectedContentVersion != report.ExpectedContentVersion || observation.CheckedAt.IsZero() {
		report.Detail = "The API returned a recheck that could not be matched to this receipt."
		return false
	}
	report.CheckedAt = &observation.CheckedAt
	if len(observation.Routes) != len(expectedPaths) {
		report.Detail = "The recheck did not return all receipt routes."
		return false
	}
	seen := make(map[string]struct{}, len(expectedPaths))
	gatewayCount := 0
	// Current servers report freshness at a common batch completion time.
	// Older servers can timestamp gateways individually. Use the latest
	// server timestamp to assess either response without CLI clock skew.
	batchEnd := observation.CheckedAt
	for _, route := range observation.Routes {
		_, expected := expectedPaths[route.Path]
		_, duplicate := seen[route.Path]
		if !expected || duplicate {
			report.Detail = "The recheck returned an unexpected or repeated route."
			return false
		}
		seen[route.Path] = struct{}{}
		if route.Detail == "" {
			gatewayCount = max(gatewayCount, len(route.Gateways))
		}
		for _, gateway := range route.Gateways {
			if gateway.CheckedAt.After(batchEnd) {
				batchEnd = gateway.CheckedAt
			}
		}
	}
	retryable := true
	report.Status = cacheVerified
	for _, observed := range observation.Routes {
		route := cacheVerifyRoute{
			Path: observed.Path, Status: cacheVerified, Detail: observed.Detail,
			Gateways: make([]cacheVerifyGateway, 0, len(observed.Gateways)),
		}
		if route.Detail != "" || len(observed.Gateways) == 0 || len(observed.Gateways) != gatewayCount {
			route.Status = cacheVerifyIncomplete
			routeRetryable := observed.Retryable || route.Detail == api.CacheRefreshGatewayDiscoveryDetail
			retryable = retryable && routeRetryable && len(observed.Gateways) == 0
			if route.Detail == "" {
				route.Detail = "The recheck did not return a complete set of gateway observations."
			}
		}
		for _, observedGateway := range observed.Gateways {
			status := cacheVerifyGatewayStatus(observedGateway, report.ExpectedContentVersion, report.MinFreshForSeconds, batchEnd)
			if status == cacheVerifyIncomplete && !cacheVerifyGatewayRetryable(observedGateway.Result) {
				retryable = false
			}
			route.Gateways = append(route.Gateways, cacheVerifyGateway{CacheSavedCheckGatewayResult: observedGateway, Status: status})
			route.Status = combineCacheVerifyStatus(route.Status, status)
		}
		report.Routes = append(report.Routes, route)
		report.Status = combineCacheVerifyStatus(report.Status, route.Status)
	}
	return report.Status == cacheVerifyIncomplete && retryable
}

func cacheVerifyGatewayRetryable(result api.CacheInspectResult) bool {
	if result.State != "unavailable" {
		return false
	}
	switch result.Reason {
	case "gateway_unavailable", "shared_cache_unavailable", "cache_changed", "prepared_cache_unavailable":
		return true
	default:
		return false
	}
}

func recheckCacheVerifyReceipt(ctx context.Context, client *api.Client, slug, rule string, receipt api.CacheRefreshReceipt, grouped bool) (api.CacheRefreshGroupRecheckResult, error) {
	if grouped {
		return client.RecheckAllCacheRefreshRoutes(ctx, slug, rule, receipt.ID)
	}
	single, err := client.RecheckCacheRefresh(ctx, slug, rule, receipt.ID, api.CacheRefreshRecheckRequest{Path: receipt.Path})
	return api.CacheRefreshGroupRecheckResult{
		ReceiptID: single.ReceiptID, Host: single.Host, ExpectedContentVersion: single.ExpectedContentVersion,
		CheckedAt: single.CheckedAt,
		Routes:    []api.CacheRefreshRouteRecheckResult{{Path: single.Path, Gateways: single.Gateways}},
	}, err
}

func cacheVerifyGatewayStatus(gateway api.CacheSavedCheckGatewayResult, expected string, minFreshForSeconds int64, batchEnd time.Time) string {
	result := gateway.Result
	if !gateway.Responded || (result.State != "fresh" && result.State != "stale") ||
		!api.ValidCacheRefreshReleaseID(result.ContentVersion) {
		return cacheVerifyIncomplete
	}
	if result.ContentVersion != expected {
		return cacheVerifyMismatch
	}
	if minFreshForSeconds > 0 {
		if result.State == "stale" {
			return cacheVerifyFreshnessFailed
		}
		if result.FreshForSeconds == nil || *result.FreshForSeconds < 0 || gateway.CheckedAt.IsZero() {
			return cacheVerifyIncomplete
		}
		// The gateway rounds remaining freshness down to seconds. Round
		// elapsed time up to keep the requested minimum conservative.
		elapsed := batchEnd.Sub(gateway.CheckedAt)
		var elapsedSeconds int64
		if elapsed > 0 {
			elapsedSeconds = int64((elapsed-1)/time.Second + 1)
		}
		if *result.FreshForSeconds-minFreshForSeconds < elapsedSeconds {
			return cacheVerifyFreshnessFailed
		}
	}
	return cacheVerified
}

// Report confirmed failures ahead of incomplete observations. A wrong
// version takes precedence over a matching copy with too little freshness.
func combineCacheVerifyStatus(current, observed string) string {
	if current == cacheVerifyMismatch || observed == cacheVerifyMismatch {
		return cacheVerifyMismatch
	}
	if current == cacheVerifyFreshnessFailed || observed == cacheVerifyFreshnessFailed {
		return cacheVerifyFreshnessFailed
	}
	if current == cacheVerifyIncomplete || observed == cacheVerifyIncomplete {
		return cacheVerifyIncomplete
	}
	return cacheVerified
}

func writeCacheVerifyReport(report cacheVerifyReport) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		var text strings.Builder
		fmt.Fprintf(&text, "Cache verification %s for receipt %s\n", report.Status, report.ReceiptID)
		if report.Host != "" && report.ExpectedContentVersion != "" {
			fmt.Fprintf(&text, "Expected version %q on %q\n", report.ExpectedContentVersion, report.Host)
		}
		if report.MinFreshForSeconds > 0 {
			fmt.Fprintf(&text, "Minimum remaining freshness %ds\n", report.MinFreshForSeconds)
		}
		if report.Attempts > 0 {
			fmt.Fprintf(&text, "Gateway recheck attempts %d\n", report.Attempts)
		}
		if report.TimedOut {
			fmt.Fprintln(&text, "The wait budget elapsed before all gateways could be verified.")
		}
		if report.Detail != "" {
			fmt.Fprintln(&text, report.Detail)
		}
		for _, route := range report.Routes {
			fmt.Fprintf(&text, "  %q  %s\n", route.Path, route.Status)
			if route.Detail != "" {
				fmt.Fprintf(&text, "    %q\n", route.Detail)
			}
			for i, gateway := range route.Gateways {
				identity := gateway.GatewayID
				if identity == "" {
					identity = strconv.Itoa(i + 1)
				}
				fmt.Fprintf(&text, "    Gateway %s  %s", identity, gateway.Status)
				if gateway.Result.State != "" {
					fmt.Fprintf(&text, "  %q", gateway.Result.State)
				}
				if gateway.Result.ContentVersion != "" {
					fmt.Fprintf(&text, "  version %q", gateway.Result.ContentVersion)
				}
				if report.MinFreshForSeconds > 0 && gateway.Result.FreshForSeconds != nil && *gateway.Result.FreshForSeconds >= 0 {
					fmt.Fprintf(&text, "  fresh for %ds", *gateway.Result.FreshForSeconds)
				}
				if gateway.Result.Reason != "" {
					fmt.Fprintf(&text, "  %q", gateway.Result.Reason)
				}
				fmt.Fprintln(&text)
			}
		}
		if _, err := io.WriteString(osStdout, text.String()); err != nil {
			return printErr("Could not write cache verification report", err)
		}
	}
	switch report.Status {
	case cacheVerified:
		return 0
	case cacheVerifyMismatch:
		return cacheVerifyMismatchExit
	case cacheVerifyFreshnessFailed:
		return cacheVerifyFreshnessFailedExit
	default:
		return cacheVerifyIncompleteExit
	}
}

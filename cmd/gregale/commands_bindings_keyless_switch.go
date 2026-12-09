package main

// adr: 20261208152756 — amendment 2: helpers for moving existing bindings off
// stored keys. `audit` finds the bindings that still hand an app a stored
// key; `keyless APP --all` switches every one of them for one app.

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

// keyedObjectStorageBinding is a binding that still hands its app a stored key.
type keyedObjectStorageBinding struct {
	App string `json:"app"`
	objectStorageBindingCLIItem
}

type keyedObjectStorageBindingList struct {
	Items []keyedObjectStorageBinding `json:"items"`
}

// keylessSwitchResult is one binding's outcome under `keyless APP --all`.
type keylessSwitchResult struct {
	keyedObjectStorageBinding
	Result string `json:"result"` // switched, refreshing or failed
	Error  string `json:"error,omitempty"`
}

type keylessSwitchResultList struct {
	App   string                `json:"app"`
	Items []keylessSwitchResult `json:"items"`
}

type keyedBindingClient interface {
	ListApps(context.Context) ([]api.AppResponse, error)
	ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error)
	ListObjectStorageComputeBindings(context.Context, string, string) (api.ObjectStorageComputeBindingList, error)
}

// collectKeyedObjectStorageBindings lists the active stored-key bindings of
// the given apps, or of every app the caller can see when apps is empty.
func collectKeyedObjectStorageBindings(ctx context.Context, client keyedBindingClient, apps []string) ([]keyedObjectStorageBinding, error) {
	if len(apps) == 0 {
		listed, err := client.ListApps(ctx)
		if err != nil {
			return nil, fmt.Errorf("list apps: %w", err)
		}
		for _, app := range listed {
			apps = append(apps, app.Slug)
		}
	}
	out := []keyedObjectStorageBinding{}
	for _, app := range apps {
		buckets, err := client.ListObjectBuckets(ctx, app)
		if err != nil {
			return nil, fmt.Errorf("list buckets of %s: %w", app, err)
		}
		for _, bucket := range buckets.Items {
			bindings, err := client.ListObjectStorageComputeBindings(ctx, app, bucket.ID)
			if err != nil {
				return nil, fmt.Errorf("list bindings of %s/%s: %w", app, bucket.Name, err)
			}
			for _, binding := range bindings.Items {
				status := strings.TrimSpace(binding.Credential.Status)
				if binding.Keyless || status == "revoked" {
					continue
				}
				out = append(out, keyedObjectStorageBinding{App: app, objectStorageBindingCLIItem: objectStorageBindingCLIView(bucket, binding)})
			}
		}
	}
	return out, nil
}

// cmdBindingsObjectStorageAudit lists the bindings that still use a stored key.
func cmdBindingsObjectStorageAudit(args []string) int {
	if len(args) > 1 || (len(args) == 1 && !api.ValidAppSlug(strings.TrimSpace(args[0]))) {
		PrintUsage(osStderr, "usage: gregale app binding object-storage audit [<app>]", "bindings")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	apps := []string{}
	if len(args) == 1 {
		apps = append(apps, strings.TrimSpace(args[0]))
	}
	items, err := collectKeyedObjectStorageBindings(context.Background(), client, apps)
	if err != nil {
		return printErr("Could not list stored-key bindings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(keyedObjectStorageBindingList{Items: items}))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No bucket binding uses a stored key.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "APP\tBUCKET\tSCOPE\tPREFIX\tPERMISSION\tBINDING ID")
	for _, item := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", item.App, item.Bucket, item.Scope, item.Prefix, item.Permission, item.ID)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(osStdout, "Switch one with `gregale app binding object-storage convert APP BUCKET BINDING_ID`, or all of an app's with `gregale app binding object-storage convert APP --all`.")
	return 0
}

// keylessAllRequested reports whether a keyless invocation asks for --all.
func keylessAllRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--all" || arg == "-all" {
			return true
		}
	}
	return false
}

// cmdBindingsObjectStorageKeylessAll switches every stored-key binding of
// one app, one rolling refresh each, after a confirmation.
func cmdBindingsObjectStorageKeylessAll(args []string) int {
	usage := "usage: gregale app binding object-storage keyless <app> --all [--yes] [--wait] [--wait-timeout DURATION] [--poll-interval DURATION]"
	fs := newFlagSet("bindings object-storage keyless", flag.ContinueOnError)
	_ = fs.Bool("all", false, "switch every stored-key binding of the app")
	yes := fs.Bool("yes", false, "switch without asking")
	wait := fs.Bool("wait", false, "wait for each old key to retire")
	waitTimeout := fs.Duration("wait-timeout", bindingRotationWaitTimeoutDefault, "maximum time to wait for each switch")
	pollInterval := fs.Duration("poll-interval", bindingRotationPollIntervalDefault, "status polling interval while waiting")
	flagArgs, positionals := splitArgsForFlags(args, "all", "yes", "wait")
	if err := fs.Parse(flagArgs); err != nil || fs.NArg() != 0 || len(positionals) != 1 || !api.ValidAppSlug(strings.TrimSpace(positionals[0])) || *waitTimeout <= 0 || *pollInterval <= 0 {
		PrintUsage(osStderr, usage, "bindings")
		return 1
	}
	app := strings.TrimSpace(positionals[0])
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	items, err := collectKeyedObjectStorageBindings(ctx, client, []string{app})
	if err != nil {
		return printErr("Could not list stored-key bindings", err)
	}
	if len(items) == 0 {
		if jsonOutput {
			return jsonOut(writeJSON(keylessSwitchResultList{App: app, Items: []keylessSwitchResult{}}))
		}
		_, _ = fmt.Fprintf(osStdout, "App %s has no bucket binding that uses a stored key.\n", app)
		return 0
	}
	if !*yes {
		question := fmt.Sprintf("Switch %d binding(s) of %s to keyless? Its instances roll onto the keyless variables and each old key stops when its refresh finishes.", len(items), app)
		if code := confirmYesNo(question, "--yes", "keyless --all"); code != 0 {
			return code
		}
	}
	options := bindingRotationWaitOptions{Wait: *wait, WaitTimeout: *waitTimeout, PollInterval: *pollInterval}
	results := switchBindingsToKeyless(ctx, client, items, options)
	failed := 0
	for _, result := range results {
		if result.Result == "failed" || (options.Wait && result.Result == "refreshing") {
			failed++
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(keylessSwitchResultList{App: app, Items: results})); code != 0 {
			return code
		}
	} else {
		renderKeylessSwitchResults(results)
	}
	if failed > 0 {
		PrintFail(osStderr, "%d of %d bindings did not finish switching", failed, len(results))
		return 1
	}
	return 0
}

type keylessSwitchClient interface {
	ConvertObjectStorageComputeBindingToKeyless(context.Context, string, string, string) (api.ObjectStorageComputeBinding, error)
	ListObjectStorageComputeBindings(context.Context, string, string) (api.ObjectStorageComputeBindingList, error)
}

// switchBindingsToKeyless converts each binding, carrying on past a failure
// so one refused binding does not strand the rest on stored keys.
func switchBindingsToKeyless(ctx context.Context, client keylessSwitchClient, items []keyedObjectStorageBinding, options bindingRotationWaitOptions) []keylessSwitchResult {
	results := make([]keylessSwitchResult, 0, len(items))
	for _, item := range items {
		result := keylessSwitchResult{keyedObjectStorageBinding: item}
		binding, err := client.ConvertObjectStorageComputeBindingToKeyless(ctx, item.App, item.BucketID, item.ID)
		if err == nil && options.Wait {
			binding, _, err = waitForBindingRotation(ctx, binding, options,
				func(binding api.ObjectStorageComputeBinding) bool { return binding.RotationPending },
				func(pollCtx context.Context) (api.ObjectStorageComputeBinding, error) {
					bindings, err := client.ListObjectStorageComputeBindings(pollCtx, item.App, item.BucketID)
					if err != nil {
						return api.ObjectStorageComputeBinding{}, err
					}
					for _, candidate := range bindings.Items {
						if candidate.ID == item.ID {
							return candidate, nil
						}
					}
					return api.ObjectStorageComputeBinding{}, fmt.Errorf("object-storage binding %q was not found", item.ID)
				},
			)
		}
		switch {
		case err != nil:
			result.Result, result.Error = "failed", err.Error()
		case binding.RotationPending:
			result.Result, result.Keyless, result.RotationPending = "refreshing", binding.Keyless, true
		default:
			result.Result, result.Keyless, result.AWSSDKDefaults = "switched", binding.Keyless, binding.AWSSDKDefaults
		}
		results = append(results, result)
	}
	return results
}

func renderKeylessSwitchResults(results []keylessSwitchResult) {
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "BUCKET\tSCOPE\tPREFIX\tBINDING ID\tRESULT")
	for _, result := range results {
		outcome := result.Result
		if result.Error != "" {
			outcome += ": " + result.Error
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", result.Bucket, result.Scope, result.Prefix, result.ID, outcome)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(osStdout, "If gregale.yaml declares these buckets, add `keyless: true` to their entries so the next deploy keeps them keyless.")
}

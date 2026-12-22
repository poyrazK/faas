// adr: 20261022203523 — amendment 2: a Data API scales out at its engine
// pool plus headroom instead of shedding requests one instance cannot serve.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// errDataAPIScaleOutUnavailable is a control plane that refuses
// per_instance_concurrency for this app (an API from before the Data API
// exemption). The API keeps working; it only does not scale out early.
var errDataAPIScaleOutUnavailable = errors.New("this control plane does not accept per-instance concurrency for the app yet")

// dataAPIScaleOutPolicy is the app's scaling policy declaring
// per_instance_concurrency for an engine pool of pool connections (0 means
// the default pool for the app's RAM), so the gateway adds an instance once
// the pool and its headroom are busy; nil when the app already declares that
// value. With keepExisting a value already on the app is left alone when it
// is an owner's choice: a value the CLI never declares by default, or any
// value beside a DATA_API_POOL (poolSet). A default the CLI declared for
// another pool or app size moves to this one (ADR-20261021180534 amendment 1).
func dataAPIScaleOutPolicy(app api.AppResponse, pool int, keepExisting, poolSet bool) *api.ScalingPolicy {
	current := 0
	if app.ScalingPolicy != nil {
		current = app.ScalingPolicy.PerInstanceConcurrency
	}
	want := api.DataAPIPerInstanceConcurrency(pool, app.RAMMB)
	if current == want {
		return nil
	}
	if keepExisting && current != 0 && (poolSet || !api.IsDataAPIDefaultPerInstanceConcurrency(current)) {
		return nil
	}
	policy := scalingPolicyFromApp(app)
	policy.PerInstanceConcurrency = want
	return policy
}

// dataAPIScaleOutPolicyChecked is dataAPIScaleOutPolicy that reads whether
// the app sets DATA_API_POOL when a kept default would otherwise move.
// poolSet is what the caller already knows (a pool in the same request).
func dataAPIScaleOutPolicyChecked(ctx context.Context, client *api.Client, app api.AppResponse, pool int, keepExisting, poolSet bool) *api.ScalingPolicy {
	if keepExisting && !poolSet && dataAPIScaleOutPolicy(app, pool, true, false) != nil && app.ScalingPolicy != nil && app.ScalingPolicy.PerInstanceConcurrency != 0 {
		poolSet = dataAPIPoolConfigured(ctx, client, app.Slug)
	}
	return dataAPIScaleOutPolicy(app, pool, keepExisting, poolSet)
}

// dataAPIPoolConfigured reports whether the app sets DATA_API_POOL in its
// default scope. A failed read counts as set, so the stored value stays.
func dataAPIPoolConfigured(ctx context.Context, client *api.Client, slug string) bool {
	list, err := client.ListSecrets(ctx, slug)
	if err != nil {
		return true
	}
	for _, secret := range list.Secrets {
		if secret.Key == dataAPIPoolKey {
			return true
		}
	}
	return false
}

// dataAPIScaleOutRefused reports whether the control plane refused the
// per_instance_concurrency field itself.
func dataAPIScaleOutRefused(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusUnprocessableEntity && strings.Contains(apiErr.Problem.Detail, "per_instance_concurrency")
}

// applyDataAPIScaleOut writes dataAPIScaleOutPolicy for an app already read.
// It returns the value the app now declares.
func applyDataAPIScaleOut(ctx context.Context, client *api.Client, app api.AppResponse, pool int, keepExisting bool) (int, error) {
	policy := dataAPIScaleOutPolicyChecked(ctx, client, app, pool, keepExisting, false)
	if policy == nil {
		if app.ScalingPolicy == nil {
			return 0, nil
		}
		return app.ScalingPolicy.PerInstanceConcurrency, nil
	}
	if _, err := client.UpdateApp(ctx, app.Slug, api.UpdateAppRequest{ScalingPolicy: policy}); err != nil {
		if dataAPIScaleOutRefused(err) {
			return 0, errDataAPIScaleOutUnavailable
		}
		return 0, fmt.Errorf("set per-instance concurrency: %w", err)
	}
	return policy.PerInstanceConcurrency, nil
}

// setDataAPIScaleOut reads the app, then applies dataAPIScaleOutPolicy.
func setDataAPIScaleOut(ctx context.Context, client *api.Client, slug string, pool int, keepExisting bool) (int, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return 0, fmt.Errorf("read app before updating per-instance concurrency: %w", err)
	}
	if app.Slug == "" {
		app.Slug = slug
	}
	return applyDataAPIScaleOut(ctx, client, app, pool, keepExisting)
}

// reportDataAPIScaleOut warns about a refused field and returns any other
// failure for the caller to report.
func reportDataAPIScaleOut(w io.Writer, slug string, err error) error {
	if errors.Is(err, errDataAPIScaleOutUnavailable) {
		PrintWarn(w, "%s: %v; one instance serves its pool and refuses the rest with 503 data_api_overloaded until the control plane is upgraded", slug, err)
		return nil
	}
	return err
}

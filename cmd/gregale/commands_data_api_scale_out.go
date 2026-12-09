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

// setDataAPIScaleOut declares per_instance_concurrency for a Data API whose
// engine pool is pool connections (0 means the default pool), so the gateway
// adds an instance once the pool and its headroom are busy. With keepExisting
// a value already on the app is left alone: an owner's choice, or an API set
// up before. It returns the value the app now declares.
func setDataAPIScaleOut(ctx context.Context, client *api.Client, slug string, pool int, keepExisting bool) (int, error) {
	policy, err := cliScalingPolicyPatchWithQueues(ctx, client, slug, "", 0, 0, false, false, false, 0, 0, false, false)
	if err != nil {
		return 0, err
	}
	want := api.DataAPIPerInstanceConcurrency(pool)
	if policy.PerInstanceConcurrency == want || (keepExisting && policy.PerInstanceConcurrency != 0) {
		return policy.PerInstanceConcurrency, nil
	}
	policy.PerInstanceConcurrency = want
	if _, err := client.UpdateApp(ctx, slug, api.UpdateAppRequest{ScalingPolicy: policy}); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusUnprocessableEntity && strings.Contains(apiErr.Problem.Detail, "per_instance_concurrency") {
			return 0, errDataAPIScaleOutUnavailable
		}
		return 0, fmt.Errorf("set per-instance concurrency: %w", err)
	}
	return want, nil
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

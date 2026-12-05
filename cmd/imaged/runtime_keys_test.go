// adr: 20261101215228
package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
)

// imaged applies the request-concurrency keys next to the platform flags, so
// the Postgres pool size it stamps follows the per-instance limit the
// gateways and schedd enforce.
func TestRuntimeKeysApplyRequestConcurrency(t *testing.T) {
	t.Cleanup(func() { api.SetRequestConcurrency(api.RequestConcurrency{}) })
	flags := platformflags.NewSet(capflags.Bootstrap(func(string) string { return "" }))
	keys, apply := runtimeKeys(flags, &runtimeconfig.RequestConcurrency{}, &atomic.Bool{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, key := range runtimeconfig.RequestConcurrencyKeys {
		if !slices.Contains(keys, key) {
			t.Fatalf("keys %v miss %s", keys, key)
		}
	}
	for key, value := range map[string]string{
		runtimeconfig.KeyAppRequestConcurrencyDefault: "80",
		runtimeconfig.KeyAppRequestConcurrencyMax:     "1000",
	} {
		if err := apply(context.Background(), key, json.RawMessage(value), 1); err != nil {
			t.Fatalf("apply %s: %v", key, err)
		}
	}
	if got := api.CurrentRequestConcurrency(); got != (api.RequestConcurrency{Default: 80, Max: 1000}) {
		t.Fatalf("applied %+v, want default 80 and max 1000", got)
	}
	if got := api.MustLimitsFor(api.PlanFree).PostgresPoolMax(0); got != api.PostgresPoolMaxPerInstance {
		t.Fatalf("Free pool = %d, want %d", got, api.PostgresPoolMaxPerInstance)
	}
	if err := apply(context.Background(), runtimeconfig.KeyAppRequestConcurrencyMax, json.RawMessage(`"x"`), 2); err == nil {
		t.Fatal("a non-integer maximum applied")
	}
}

// adr: 20261204195146 — imaged applies dev_layer_upload_async_enabled hot.
func TestRuntimeKeysApplyDevLayerUploadAsync(t *testing.T) {
	flags := platformflags.NewSet(capflags.Bootstrap(func(string) string { return "" }))
	enabled := &atomic.Bool{}
	keys, apply := runtimeKeys(flags, &runtimeconfig.RequestConcurrency{}, enabled, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !slices.Contains(keys, runtimeconfig.KeyDevLayerUploadAsync) {
		t.Fatalf("keys %v miss %s", keys, runtimeconfig.KeyDevLayerUploadAsync)
	}
	for _, value := range []string{"true", "false"} {
		if err := apply(context.Background(), runtimeconfig.KeyDevLayerUploadAsync, json.RawMessage(value), 1); err != nil {
			t.Fatalf("apply %s: %v", value, err)
		}
		if got := enabled.Load(); got != (value == "true") {
			t.Fatalf("after %s: enabled = %v", value, got)
		}
	}
	if err := apply(context.Background(), runtimeconfig.KeyDevLayerUploadAsync, json.RawMessage(`"yes"`), 2); err == nil {
		t.Fatal("a non-boolean value applied")
	}
}

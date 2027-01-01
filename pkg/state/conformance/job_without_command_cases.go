package conformance

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

// testJobWithoutCommand pins that every way to create a job accepts no command
// (the image's own runs): a nil one reached the not-null column as NULL and
// the create failed (prod hunt r147).
func testJobWithoutCommand(t *testing.T, fx *Fixture) {
	quota, ok := fx.Store.(interface {
		JobCreateIfUnderQuota(ctx context.Context, accountID, name, kind, imageRef string, command []string, ramMB, taskTimeoutSec, maxParallelism, retryMax int, envOverrides json.RawMessage, limit int) (state.Job, error)
		JobCreateScheduledIfUnderQuota(context.Context, state.Job, int) (state.Job, error)
	})
	if !ok {
		t.Fatal("store does not implement job creation under a quota")
	}
	const image = "ghcr.io/onebox-faas/conformance:latest"
	name := func() string { return "no-command-" + uuid.NewString()[:8] }
	const limit = 1000
	for label, create := range map[string]func() (state.Job, error){
		"JobCreate": func() (state.Job, error) {
			return fx.Store.JobCreate(fx.Ctx, fx.Account.ID, name(), "batch", image, nil, 128, 60, 1, 0, nil)
		},
		"JobCreateIfUnderQuota": func() (state.Job, error) {
			return quota.JobCreateIfUnderQuota(fx.Ctx, fx.Account.ID, name(), "batch", image, nil, 128, 60, 1, 0, nil, limit)
		},
		"JobCreateScheduledIfUnderQuota": func() (state.Job, error) {
			return quota.JobCreateScheduledIfUnderQuota(fx.Ctx, state.Job{AccountID: fx.Account.ID, Name: name(), Kind: "batch", ImageRef: image,
				RAMMB: 128, TaskTimeoutS: 60, MaxParallelism: 1, CronSchedule: "0 3 * * *", CronTimezone: "UTC"}, limit)
		},
	} {
		job, err := create()
		if err != nil {
			t.Errorf("%s without a command: %v", label, err)
			continue
		}
		if len(job.Command) != 0 {
			t.Errorf("%s command = %q, want none", label, job.Command)
		}
	}
}

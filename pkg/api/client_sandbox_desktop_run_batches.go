package api

// Batches and schedules of desktop runs (ADR-20261215080439 amendment 10). They
// answer as a browser run's do.

import (
	"context"
	"net/url"
)

const (
	desktopRunBatchesPath   = "/v1/desktop-run-batches"
	desktopRunSchedulesPath = "/v1/desktop-run-schedules"
)

// CreateSandboxDesktopRunBatch queues a run for each of req's inputs. The
// answer has no items; read them with GetSandboxDesktopRunBatch.
func (c *Client) CreateSandboxDesktopRunBatch(ctx context.Context, req SandboxDesktopRunBatchRequest) (SandboxBrowserRunBatch, error) {
	return c.runBatchWithoutItems(ctx, desktopRunBatchesPath, req)
}

// ListSandboxDesktopRunBatches lists the newest batches, without their items;
// schedule keeps the ones it started.
func (c *Client) ListSandboxDesktopRunBatches(ctx context.Context, schedule string) (SandboxBrowserRunBatchList, error) {
	return c.listRunBatches(ctx, desktopRunBatchesPath, schedule)
}

// GetSandboxDesktopRunBatch reads a batch with at most limit of its items that
// follow after, as GetSandboxBrowserRunBatch does.
func (c *Client) GetSandboxDesktopRunBatch(ctx context.Context, id string, after, limit int) (SandboxBrowserRunBatch, error) {
	return c.getRunBatch(ctx, desktopRunBatchesPath, id, after, limit)
}

// CancelSandboxDesktopRunBatch cancels a batch's waiting and active runs. The
// answer has no items.
func (c *Client) CancelSandboxDesktopRunBatch(ctx context.Context, id string) (SandboxBrowserRunBatch, error) {
	return c.runBatchWithoutItems(ctx, desktopRunBatchesPath+"/"+url.PathEscape(id)+"/cancel", nil)
}

// PutSandboxDesktopRunSchedule saves a schedule, over one of the same name.
func (c *Client) PutSandboxDesktopRunSchedule(ctx context.Context, name string, req SandboxDesktopRunScheduleRequest) (SandboxBrowserRunSchedule, error) {
	var out SandboxBrowserRunSchedule
	return out, c.do(ctx, "PUT", desktopRunSchedulesPath+"/"+url.PathEscape(name), req, &out)
}

// ListSandboxDesktopRunSchedules lists the account's schedules by name.
func (c *Client) ListSandboxDesktopRunSchedules(ctx context.Context) (SandboxBrowserRunScheduleList, error) {
	var out SandboxBrowserRunScheduleList
	return out, c.do(ctx, "GET", desktopRunSchedulesPath, nil, &out)
}

// GetSandboxDesktopRunSchedule reads a schedule.
func (c *Client) GetSandboxDesktopRunSchedule(ctx context.Context, name string) (SandboxBrowserRunSchedule, error) {
	var out SandboxBrowserRunSchedule
	return out, c.do(ctx, "GET", desktopRunSchedulesPath+"/"+url.PathEscape(name), nil, &out)
}

// DeleteSandboxDesktopRunSchedule deletes a schedule; runs it started go on.
func (c *Client) DeleteSandboxDesktopRunSchedule(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", desktopRunSchedulesPath+"/"+url.PathEscape(name), nil, nil)
}

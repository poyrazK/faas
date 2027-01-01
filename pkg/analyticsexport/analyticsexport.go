// Package analyticsexport delivers product analytics events to customer
// export destinations (ADR 20261205221000 §5): daily gzipped NDJSON files
// to an S3-compatible bucket, and a signed webhook stream. meterd runs it.
package analyticsexport

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// SealNamespace is the secretbox namespace of a destination's secret: a
// bucket's secret access key or a webhook's signing secret.
const SealNamespace = "analytics_export_target"

const (
	// Interval is how often the runner claims due destinations.
	Interval = time.Minute
	// lease bounds one run; a crashed meterd's claim frees after it.
	lease = 10 * time.Minute
	// claimLimit bounds the destinations one pass runs.
	claimLimit = 20
	// retryAfter is the wait after a failed run.
	retryAfter = 30 * time.Minute
	// webhookBatchesPerRun bounds the webhook batches one run sends.
	webhookBatchesPerRun = 20
	// webhookPagesPerRun bounds the pages one webhook run reads: most of an
	// import's pages hold nothing to send.
	webhookPagesPerRun = 100
	// daySettle waits after midnight UTC so late events land in the day's
	// file.
	daySettle = 15 * time.Minute
	// lastErrorMax bounds the stored error (the column's CHECK).
	lastErrorMax = 1024
)

// Store is what the runner needs from pkg/state.
type Store interface {
	ExportAnalyticsEvents(ctx context.Context, q state.AnalyticsExportQuery) ([]state.AnalyticsExportRow, error)
	ClaimAnalyticsExportDestinations(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]state.AnalyticsExportDestination, error)
	SettleAnalyticsExportDestination(ctx context.Context, in state.AnalyticsExportSettle) error
}

// ObjectPutter writes one object to a customer bucket.
type ObjectPutter func(ctx context.Context, cfg BucketConfig, key string, body []byte) error

// Runner claims due destinations and delivers to them.
type Runner struct {
	Store Store
	// Identities open sealed destination secrets (the alerting domain,
	// then the fleet identity).
	Identities func() []*agekey.Identity
	Log        *slog.Logger
	Now        func() time.Time
	// HTTPClient sends webhooks and bucket requests; nil uses the
	// egress-guarded webhookout client.
	HTTPClient *http.Client
	// Put writes bucket objects; nil uses S3.
	Put ObjectPutter
	// FileRows and BatchRows bound a bucket file and a webhook batch.
	FileRows, BatchRows, PageRows int
}

// Run claims and delivers every Interval until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		r.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass runs every due destination once.
func (r *Runner) Pass(ctx context.Context) {
	now := r.now()
	due, err := r.Store.ClaimAnalyticsExportDestinations(ctx, now, lease, claimLimit)
	if err != nil {
		r.log().WarnContext(ctx, "analytics export: claim", "err", err)
		return
	}
	for _, d := range due {
		settle := r.deliver(ctx, d, now)
		if err := r.Store.SettleAnalyticsExportDestination(ctx, settle); err != nil {
			r.log().WarnContext(ctx, "analytics export: settle", "err", err, "destination", d.ID)
		}
	}
}

func (r *Runner) deliver(ctx context.Context, d state.AnalyticsExportDestination, now time.Time) state.AnalyticsExportSettle {
	settle := state.AnalyticsExportSettle{ID: d.ID, Now: now, CursorEventID: d.CursorEventID}
	secret, err := r.open(d.SecretSealed)
	if err == nil {
		switch d.Kind {
		case state.AnalyticsExportBucket:
			err = r.deliverBucket(ctx, d, secret, now, &settle)
		case state.AnalyticsExportWebhook:
			err = r.deliverWebhook(ctx, d, secret, now, &settle)
		default:
			err = fmt.Errorf("unknown destination kind %q", d.Kind)
		}
	}
	if err != nil {
		r.log().WarnContext(ctx, "analytics export: deliver", "err", err, "destination", d.ID, "kind", d.Kind)
		settle.Succeeded, settle.NextAttemptAt = false, now.Add(retryAfter)
		settle.LastError = truncate(err.Error(), lastErrorMax)
		return settle
	}
	settle.Succeeded = true
	return settle
}

func (r *Runner) open(sealed []byte) ([]byte, error) {
	var ids []*agekey.Identity
	if r.Identities != nil {
		ids = r.Identities()
	}
	if len(ids) == 0 {
		return nil, errors.New("no identity opens destination secrets")
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(ids, sealed)
	if err != nil || ns != SealNamespace {
		return nil, errors.New("the destination secret does not open")
	}
	return plaintext, nil
}

// deliverWebhook sends the events after the cursor in signed batches.
func (r *Runner) deliverWebhook(ctx context.Context, d state.AnalyticsExportDestination, secret []byte, now time.Time, settle *state.AnalyticsExportSettle) error {
	dispatcher := webhookout.NewDispatcher(webhookout.DispatcherOptions{MaxAttempts: 3, HTTPClient: r.HTTPClient, HeaderSet: webhookout.HeaderSetWebhook, Logger: r.Log})
	target := webhookout.Target{URL: d.Config["url"], Signer: webhookout.NewSigner(secret)}
	settle.NextAttemptAt = now.Add(Interval)
	limit := r.batchRows()
	for sent, read := 0, 0; sent < webhookBatchesPerRun && read < webhookPagesPerRun; read++ {
		rows, err := r.Store.ExportAnalyticsEvents(ctx, state.AnalyticsExportQuery{EnvironmentID: d.EnvironmentID,
			From: time.Unix(0, 0).UTC(), Until: now, AfterID: settle.CursorEventID, Limit: limit})
		if err != nil || len(rows) == 0 {
			return err
		}
		batch, last, more := r.webhookBatch(rows, limit)
		if len(batch) > 0 {
			res := dispatcher.Dispatch(ctx, target, webhookout.Event{ID: d.ID + "-" + strconv.FormatInt(last, 10), OccurredAt: now,
				Rule: "analytics.events", RuleName: "analytics.events", Payload: map[string]any{"environment": d.Config["environment"], "events": batch}})
			if res.Err != nil {
				return fmt.Errorf("webhook answered %d: %w", res.StatusCode, res.Err)
			}
			sent++
		}
		settle.CursorEventID = last
		if !more {
			return nil
		}
		// A page with imported history reads further ahead, so a long import
		// does not hold back the live events written during it.
		if limit = r.batchRows(); len(batch) < min(len(rows), limit) {
			limit = r.pageRows()
		}
	}
	settle.NextAttemptAt = now // more waiting: run again on the next pass
	return nil
}

// webhookBatch is the live events of a page to send next, the ID the cursor
// moves to, and whether events after it may wait.
func (r *Runner) webhookBatch(rows []state.AnalyticsExportRow, limit int) (batch []state.AnalyticsExportRow, last int64, more bool) {
	batch = live(rows)
	if len(batch) > r.batchRows() {
		batch = batch[:r.batchRows()]
		return batch, batch[len(batch)-1].ID, true
	}
	return batch, rows[len(rows)-1].ID, len(rows) == limit
}

// live leaves out imported history: it came from another tool, and a
// destination gets only what happened here (ADR-20270101182500 §5).
func live(rows []state.AnalyticsExportRow) []state.AnalyticsExportRow {
	out := make([]state.AnalyticsExportRow, 0, len(rows))
	for _, row := range rows {
		if row.Source != state.AnalyticsSourceImport {
			out = append(out, row)
		}
	}
	return out
}

// deliverBucket writes the next complete UTC day as gzipped NDJSON files.
func (r *Runner) deliverBucket(ctx context.Context, d state.AnalyticsExportDestination, secret []byte, now time.Time, settle *state.AnalyticsExportSettle) error {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := today.AddDate(0, 0, -1)
	if d.ExportedThroughDay != nil {
		day = d.ExportedThroughDay.UTC().AddDate(0, 0, 1)
	}
	if !day.Before(today) || now.Before(today.Add(daySettle)) {
		settle.NextAttemptAt = nextDay(now)
		return nil
	}
	cfg := bucketConfig(d.Config, string(secret))
	if err := r.writeDay(ctx, d, cfg, day, now); err != nil {
		return err
	}
	settle.ExportedThroughDay = &day
	settle.NextAttemptAt = now
	if !day.AddDate(0, 0, 1).Before(today) {
		settle.NextAttemptAt = nextDay(now)
	}
	return nil
}

func (r *Runner) writeDay(ctx context.Context, d state.AnalyticsExportDestination, cfg BucketConfig, day, now time.Time) error {
	var (
		after int64
		file  = 1
		buf   bytes.Buffer
		rows  int
	)
	flush := func() error {
		if rows == 0 {
			return nil
		}
		gz, err := gzipBytes(buf.Bytes())
		if err != nil {
			return err
		}
		if err := r.put(ctx, cfg, ObjectKey(cfg.Prefix, d.Config["environment"], day, file), gz); err != nil {
			return err
		}
		buf.Reset()
		rows, file = 0, file+1
		return nil
	}
	enc := json.NewEncoder(&buf)
	for {
		page, err := r.Store.ExportAnalyticsEvents(ctx, state.AnalyticsExportQuery{EnvironmentID: d.EnvironmentID,
			From: day, Until: day.AddDate(0, 0, 1), AfterID: after, Limit: r.pageRows()})
		if err != nil {
			return err
		}
		for _, row := range live(page) {
			if err := enc.Encode(row); err != nil {
				return err
			}
			if rows++; rows >= r.fileRows() {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if len(page) < r.pageRows() {
			return flush()
		}
		after = page[len(page)-1].ID
	}
}

// ObjectKey is <prefix>/environment=<slug>/date=YYYY-MM-DD/events-<n>.ndjson.gz.
func ObjectKey(prefix, environment string, day time.Time, n int) string {
	key := fmt.Sprintf("environment=%s/date=%s/events-%d.ndjson.gz", environment, day.Format(time.DateOnly), n)
	if prefix != "" {
		key = prefix + "/" + key
	}
	return key
}

func gzipBytes(b []byte) ([]byte, error) {
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func nextDay(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1).Add(daySettle)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Runner) put(ctx context.Context, cfg BucketConfig, key string, body []byte) error {
	if r.Put != nil {
		return r.Put(ctx, cfg, key, body)
	}
	return putS3(ctx, r.HTTPClient, cfg, key, body)
}

func (r *Runner) fileRows() int  { return positiveOr(r.FileRows, api.AnalyticsExportBucketFileRows) }
func (r *Runner) batchRows() int { return positiveOr(r.BatchRows, api.AnalyticsExportWebhookBatch) }
func (r *Runner) pageRows() int  { return positiveOr(r.PageRows, api.AnalyticsExportPageRows) }

func positiveOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

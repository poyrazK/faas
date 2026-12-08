// Package analyticsarchive is the product analytics cold tier (ADR
// 20261208165344): raw events older than api.AnalyticsHotDays of a plan
// with a longer retention move, one (environment, UTC day) at a time, to
// the runtime-log archive bucket as gzipped NDJSON sealed to the account
// seal domain, and leave a day summary in Postgres.
package analyticsarchive

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prefix is where archived analytics days live in the archive bucket.
const Prefix = "faas-analytics/"

// contentType marks an archived day: age-sealed gzipped NDJSON.
const contentType = "application/octet-stream"

// listPageKeys is the erasure list page size.
const listPageKeys = 1000

const (
	// PassTimeout bounds one archive pass, so it never holds up the rest of
	// the reconciler and a claim is never held past ClaimStale.
	PassTimeout = 4 * time.Minute
	// ClaimStale is when another archiver may take over an abandoned claim.
	ClaimStale = time.Hour
	// RetryAfter is how long a day that failed waits before it is tried
	// again, so failing days never take every slot of a pass.
	RetryAfter = time.Hour
	// candidateFactor reads more candidates than a pass archives, so days
	// waiting out RetryAfter do not starve the rest.
	candidateFactor = 5
)

// Objects is the slice of logarchive.S3Client the cold tier needs.
type Objects interface {
	PutObject(ctx context.Context, key, contentType string, r io.Reader, size int64) error
	OpenObject(ctx context.Context, key string) (io.ReadCloser, error)
	ListObjectKeys(ctx context.Context, prefix, marker string, maxKeys int) ([]string, string, error)
	DeleteObject(ctx context.Context, key string) error
}

// Events reads raw events a page at a time.
type Events interface {
	ExportAnalyticsEvents(ctx context.Context, q state.AnalyticsExportQuery) ([]state.AnalyticsExportRow, error)
}

// Key is the object of one environment's archived UTC day.
func Key(accountID, environmentID string, day time.Time) string {
	return fmt.Sprintf("%s%s/%s/%s.ndjson.gz.age", Prefix, accountID, environmentID, state.AnalyticsDay(day).Format("2006/01/02"))
}

// ColdPlans are the plans whose retention exceeds the hot window, sorted.
func ColdPlans(retentionDays map[string]int) []string {
	var out []string
	for p, days := range retentionDays {
		if days > api.AnalyticsHotDays {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Archiver moves old days out of Postgres and deletes archived days past
// their retention.
type Archiver struct {
	Store   state.AnalyticsArchiveStore
	Events  Events
	Objects Objects
	// Recipients are who an archived day is sealed to: the account seal
	// domain (and its legacy recipient while the domain is staged).
	Recipients func() ([]age.Recipient, error)
	Metrics    *Metrics
	Log        *slog.Logger
	// Failed holds when each (environment, day) last failed; the caller
	// keeps it across passes. Nil retries every day every pass.
	Failed map[string]time.Time
}

// Run is one pass, bounded by PassTimeout: expire, then archive up to
// api.AnalyticsArchiveDaysPerPass days. A failing day or expiry is logged,
// counted and retried later; a failing day keeps its raw events.
func (a Archiver) Run(ctx context.Context, now time.Time, retentionDays map[string]int) error {
	if a.Store == nil || a.Objects == nil || a.Events == nil || a.Recipients == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, PassTimeout)
	defer cancel()
	cold := ColdPlans(retentionDays)
	if err := a.expire(ctx, now, retentionDays, cold); err != nil {
		return err
	}
	if len(cold) == 0 {
		return nil
	}
	days, err := a.Store.AnalyticsArchiveCandidates(ctx, api.AnalyticsHotStart(now), cold, candidateFactor*api.AnalyticsArchiveDaysPerPass)
	if err != nil {
		return err
	}
	tried := 0
	for _, c := range days {
		if ctx.Err() != nil || tried == api.AnalyticsArchiveDaysPerPass {
			return ctx.Err()
		}
		k := c.EnvironmentID + "/" + c.Day.Format(time.DateOnly)
		if at, ok := a.Failed[k]; ok && now.Sub(at) < RetryAfter {
			continue
		}
		tried++
		if err := a.archiveDay(ctx, c, now); err != nil {
			if a.Failed != nil {
				a.Failed[k] = now
			}
			a.Metrics.archived("err")
			a.log().WarnContext(ctx, "analytics archive: day failed", "err", err,
				"environment", c.EnvironmentID, "day", c.Day.Format(time.DateOnly))
			continue
		}
		delete(a.Failed, k)
	}
	return nil
}

// archiveDay claims the day, writes its object and marks it done unless it
// is done already, then deletes a bounded number of the day's raw events.
// Raw events are deleted only from a done day, and a day is done only by
// the archiver whose claim was live, so a sealed object always holds every
// event of its day.
func (a Archiver) archiveDay(ctx context.Context, c state.AnalyticsArchiveCandidate, now time.Time) error {
	d, ok, err := a.Store.AnalyticsArchiveDay(ctx, c.EnvironmentID, c.Day)
	if err != nil {
		return err
	}
	if !ok || !d.Done {
		claim := uuid.NewString()
		key := Key(c.AccountID, c.EnvironmentID, c.Day)
		got, err := a.Store.ClaimAnalyticsArchiveDay(ctx, state.AnalyticsArchivedDay{AccountID: c.AccountID,
			EnvironmentID: c.EnvironmentID, Day: c.Day, ObjectKey: key}, claim, now, now.Add(-ClaimStale))
		if err != nil || !got {
			return err // another archiver holds the day
		}
		body, events, err := a.seal(ctx, c.EnvironmentID, c.Day)
		if err != nil {
			return err
		}
		if err := a.Objects.PutObject(ctx, key, contentType, bytes.NewReader(body), int64(len(body))); err != nil {
			return fmt.Errorf("put %s: %w", key, err)
		}
		done, err := a.Store.CompleteAnalyticsArchiveDay(ctx, c.EnvironmentID, c.Day, claim, events, int64(len(body)))
		if err != nil {
			return err
		}
		if !done {
			return errors.New("archive claim taken over before completion")
		}
		a.Metrics.archived("ok")
	}
	for range api.AnalyticsArchiveDeleteBatches {
		n, err := a.Store.DeleteAnalyticsEventsOfDay(ctx, c.EnvironmentID, c.Day, api.AnalyticsSweepBatch)
		if err != nil {
			return err
		}
		if n < api.AnalyticsSweepBatch {
			return nil
		}
	}
	return nil
}

// seal reads the day's raw events in id order into sealed gzipped NDJSON.
func (a Archiver) seal(ctx context.Context, environmentID string, day time.Time) ([]byte, int64, error) {
	recipients, err := a.Recipients()
	if err != nil {
		return nil, 0, fmt.Errorf("archive recipients: %w", err)
	}
	if len(recipients) == 0 {
		return nil, 0, errors.New("archive recipients: none")
	}
	var buf bytes.Buffer
	sealed, err := age.Encrypt(&buf, recipients...)
	if err != nil {
		return nil, 0, fmt.Errorf("seal: %w", err)
	}
	zw := gzip.NewWriter(sealed)
	enc := json.NewEncoder(zw)
	q := state.AnalyticsExportQuery{EnvironmentID: environmentID, From: day, Until: day.AddDate(0, 0, 1), Limit: api.AnalyticsExportPageRows}
	var events int64
	for {
		rows, err := a.Events.ExportAnalyticsEvents(ctx, q)
		if err != nil {
			return nil, 0, err
		}
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return nil, 0, fmt.Errorf("encode: %w", err)
			}
		}
		events += int64(len(rows))
		if len(rows) < q.Limit {
			break
		}
		q.AfterID = rows[len(rows)-1].ID
	}
	if err := zw.Close(); err != nil {
		return nil, 0, fmt.Errorf("gzip: %w", err)
	}
	if err := sealed.Close(); err != nil {
		return nil, 0, fmt.Errorf("seal: %w", err)
	}
	return buf.Bytes(), events, nil
}

// expire deletes archived days past their plan's retention, of plans
// without a cold tier and of deleted environments: the object first, then
// the row and summaries.
func (a Archiver) expire(ctx context.Context, now time.Time, retentionDays map[string]int, cold []string) error {
	days, err := a.Store.ExpiredAnalyticsArchiveDays(ctx, now, retentionDays, cold, api.AnalyticsArchiveExpirePerPass)
	if err != nil {
		return err
	}
	for _, d := range days {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := a.Objects.DeleteObject(ctx, d.ObjectKey)
		if err == nil {
			err = a.Store.ForgetAnalyticsArchiveDay(ctx, d.EnvironmentID, d.Day)
		}
		if err != nil {
			// One stuck object must not stop archiving for everyone.
			a.log().WarnContext(ctx, "analytics archive: expire failed", "err", err, "key", d.ObjectKey)
			continue
		}
		a.Metrics.expired()
	}
	return nil
}

func (a Archiver) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

// Reader opens archived days.
type Reader struct {
	Objects    Objects
	Identities func() []age.Identity
}

// DayPage is one page read from an archived day.
type DayPage struct {
	Rows []state.AnalyticsExportRow
	// More reports a matching event after Rows in the same day.
	More bool
}

// ReadDay streams an archived day and returns up to limit events with an
// id above afterID, the given name (any when empty) and at in [from, until).
func (r Reader) ReadDay(ctx context.Context, key string, afterID int64, name string, from, until time.Time, limit int) (DayPage, error) {
	if r.Objects == nil || r.Identities == nil {
		return DayPage{}, errors.New("analytics archive: no archive bucket")
	}
	body, err := r.Objects.OpenObject(ctx, key)
	if err != nil {
		return DayPage{}, fmt.Errorf("open %s: %w", key, err)
	}
	defer func() { _ = body.Close() }()
	plain, err := age.Decrypt(body, r.Identities()...)
	if err != nil {
		return DayPage{}, fmt.Errorf("unseal %s: %w", key, err)
	}
	zr, err := gzip.NewReader(plain)
	if err != nil {
		return DayPage{}, fmt.Errorf("gunzip %s: %w", key, err)
	}
	dec := json.NewDecoder(bufio.NewReader(zr))
	var page DayPage
	for {
		var row state.AnalyticsExportRow
		if err := dec.Decode(&row); errors.Is(err, io.EOF) {
			return page, nil
		} else if err != nil {
			return DayPage{}, fmt.Errorf("decode %s: %w", key, err)
		}
		if row.ID <= afterID || (name != "" && row.Name != name) || row.At.Before(from) || !row.At.Before(until) {
			continue
		}
		if len(page.Rows) == limit {
			page.More = true
			return page, nil
		}
		page.Rows = append(page.Rows, row)
	}
}

// EraseAccount deletes every archived day of an account (DPA §11). The
// rows go with the account.
func EraseAccount(ctx context.Context, objects Objects, accountID string) (int, error) {
	if objects == nil {
		return 0, nil
	}
	prefix := Prefix + accountID + "/"
	deleted, marker := 0, ""
	for {
		keys, next, err := objects.ListObjectKeys(ctx, prefix, marker, listPageKeys)
		if err != nil {
			return deleted, fmt.Errorf("list %s: %w", prefix, err)
		}
		for _, key := range keys {
			if err := objects.DeleteObject(ctx, key); err != nil {
				return deleted, fmt.Errorf("delete %s: %w", key, err)
			}
			deleted++
		}
		if next == "" {
			return deleted, nil
		}
		marker = next
	}
}

// Metrics counts archive work; a nil *Metrics counts nothing.
type Metrics struct {
	days    *prometheus.CounterVec
	expires prometheus.Counter
}

// NewMetrics registers apid_analytics_archive_days_total{status} and
// apid_analytics_archive_expired_days_total on reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		days: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "apid_analytics_archive_days_total",
			Help: "Analytics (environment, day) pairs the cold tier archived (ADR 20261208165344). status is ok or err; an err day keeps its raw events and is retried next pass.",
		}, []string{"status"}),
		expires: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "apid_analytics_archive_expired_days_total",
			Help: "Archived analytics days deleted past their plan's retention (ADR 20261208165344).",
		}),
	}
	if reg != nil {
		reg.MustRegister(m.days, m.expires)
	}
	return m
}

func (m *Metrics) archived(status string) {
	if m != nil {
		m.days.WithLabelValues(status).Inc()
	}
}

func (m *Metrics) expired() {
	if m != nil {
		m.expires.Inc()
	}
}

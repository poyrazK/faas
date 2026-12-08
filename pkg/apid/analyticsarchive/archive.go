// Package analyticsarchive is the product analytics cold tier (ADR
// 20261208165344): raw events older than api.AnalyticsHotDays of a plan
// with a longer retention move, one (environment, UTC day) at a time, to
// the runtime-log archive bucket as parts of gzipped NDJSON sealed to the
// account seal domain, and leave a day summary in Postgres.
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

// contentType marks an archived part: age-sealed gzipped NDJSON.
const contentType = "application/octet-stream"

// listPageKeys is the list page size for expiry and erasure.
const listPageKeys = 1000

const (
	// PassTimeout bounds one archive pass, so a claim is never held past
	// ClaimStale.
	PassTimeout = 4 * time.Minute
	// ClaimStale is when another archiver may take over an abandoned claim.
	ClaimStale = time.Hour
	// RetryAfter is how long a day that failed waits before it is tried
	// again, so failing days never take every slot of a pass.
	RetryAfter = time.Hour
	// scanWindowsPerPass bounds the day windows one pass looks at; each
	// window's candidate query reads one day of raw events.
	scanWindowsPerPass = 7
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

// DayPrefix is the key prefix of one environment's archived UTC day.
func DayPrefix(accountID, environmentID string, day time.Time) string {
	return fmt.Sprintf("%s%s/%s/%s/", Prefix, accountID, environmentID, state.AnalyticsDay(day).Format("2006/01/02"))
}

// PartKey is part n of an archived day.
func PartKey(dayPrefix string, n int) string {
	return fmt.Sprintf("%spart-%05d.ndjson.gz.age", dayPrefix, n)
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

// RunState is what an archiver keeps across passes.
type RunState struct {
	// Failed holds when each (environment, day) last failed.
	Failed map[string]time.Time
	// Scan is the start of the next day window to look at; zero restarts
	// at the oldest raw event.
	Scan time.Time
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
	// State carries the scan position and failures across passes; nil
	// starts each pass afresh.
	State *RunState
}

// Run is one pass, bounded by PassTimeout: expire, then archive up to
// api.AnalyticsArchiveDaysPerPass days, walking day windows from the oldest
// raw event towards the hot window. A failing day or expiry is logged,
// counted and retried later; a failing day keeps its raw events.
func (a Archiver) Run(ctx context.Context, now time.Time, retentionDays map[string]int) error {
	if a.Store == nil || a.Objects == nil || a.Events == nil || a.Recipients == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, PassTimeout)
	defer cancel()
	st := a.State
	if st == nil {
		st = &RunState{}
	}
	if st.Failed == nil {
		st.Failed = map[string]time.Time{}
	}
	cold := ColdPlans(retentionDays)
	if err := a.expire(ctx, now, retentionDays, cold); err != nil {
		return err
	}
	if len(cold) == 0 {
		return nil
	}
	hot := api.AnalyticsHotStart(now)
	if st.Scan.IsZero() || !st.Scan.Before(hot) {
		oldest, ok, err := a.Store.OldestAnalyticsEventBefore(ctx, hot)
		if err != nil || !ok {
			st.Scan = time.Time{}
			return err
		}
		st.Scan = state.AnalyticsDay(oldest)
	}
	tried := 0
	for range scanWindowsPerPass {
		if !st.Scan.Before(hot) || tried >= api.AnalyticsArchiveDaysPerPass {
			return nil
		}
		until := st.Scan.AddDate(0, 0, 1)
		if until.After(hot) {
			until = hot
		}
		days, err := a.Store.AnalyticsArchiveCandidates(ctx, st.Scan, until, now.Add(-api.AnalyticsArchiveDeleteGrace),
			cold, api.AnalyticsArchiveDaysPerPass-tried)
		if err != nil {
			return err
		}
		attempted := false
		for _, c := range days {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			k := c.EnvironmentID + "/" + c.Day.Format(time.DateOnly)
			if at, ok := st.Failed[k]; ok && now.Sub(at) < RetryAfter {
				continue
			}
			tried++
			worked, err := a.archiveDay(ctx, c, now)
			attempted = attempted || worked || err != nil
			if err != nil {
				st.Failed[k] = now
				a.Metrics.archived("err")
				a.log().WarnContext(ctx, "analytics archive: day failed", "err", err,
					"environment", c.EnvironmentID, "day", c.Day.Format(time.DateOnly))
				continue
			}
			delete(st.Failed, k)
		}
		if attempted {
			// Rows may remain in this window; look again next pass. A day
			// another archiver holds does not keep the scan here.
			return nil
		}
		st.Scan = until
	}
	return nil
}

// archiveDay claims the day, writes its parts and marks it done unless it
// is done already; a done day past api.AnalyticsArchiveDeleteGrace loses a
// bounded number of raw events. Raw events are deleted only from a done
// day, and a day is done only by the archiver whose claim was live, so the
// sealed parts always hold every event of their day.
//
// worked reports that the day was archived or lost raw events here; a day
// held elsewhere or inside its grace is not work.
func (a Archiver) archiveDay(ctx context.Context, c state.AnalyticsArchiveCandidate, now time.Time) (worked bool, err error) {
	d, ok, err := a.Store.AnalyticsArchiveDay(ctx, c.EnvironmentID, c.Day)
	if err != nil {
		return false, err
	}
	if ok && d.Done {
		if now.Sub(d.ArchivedAt) < api.AnalyticsArchiveDeleteGrace {
			return false, nil
		}
		return true, a.deleteRaw(ctx, c)
	}
	claim := uuid.NewString()
	prefix := DayPrefix(c.AccountID, c.EnvironmentID, c.Day)
	got, err := a.Store.ClaimAnalyticsArchiveDay(ctx, state.AnalyticsArchivedDay{AccountID: c.AccountID,
		EnvironmentID: c.EnvironmentID, Day: c.Day, ObjectKey: prefix}, claim, now, now.Add(-ClaimStale))
	if err != nil || !got {
		return false, err // another archiver holds the day
	}
	parts, events, size, err := a.upload(ctx, c, prefix)
	if err != nil {
		return false, err
	}
	done, err := a.Store.CompleteAnalyticsArchiveDay(ctx, state.AnalyticsArchiveCompletion{EnvironmentID: c.EnvironmentID,
		Day: c.Day, ClaimID: claim, Parts: parts, Events: events, Bytes: size, At: now})
	if err != nil {
		return false, err
	}
	if !done {
		// With the row gone (the account or environment was deleted under
		// us) nothing would ever find these parts again.
		if _, ok, err := a.Store.AnalyticsArchiveDay(ctx, c.EnvironmentID, c.Day); err == nil && !ok {
			_, _ = deletePrefix(ctx, a.Objects, prefix)
		}
		return false, errors.New("archive claim lost or account waiting for deletion")
	}
	a.Metrics.archived("ok")
	return true, nil
}

func (a Archiver) deleteRaw(ctx context.Context, c state.AnalyticsArchiveCandidate) error {
	for range api.AnalyticsArchiveDeleteBatches {
		n, err := a.Store.DeleteAnalyticsEventsOfDay(ctx, c.EnvironmentID, c.Day, api.AnalyticsSweepBatch)
		if err != nil || n < api.AnalyticsSweepBatch {
			return err
		}
	}
	return nil
}

// upload reads the day's raw events in id order and puts them as sealed
// parts of at most api.AnalyticsArchivePartRows events.
func (a Archiver) upload(ctx context.Context, c state.AnalyticsArchiveCandidate, prefix string) (int, int64, int64, error) {
	recipients, err := a.Recipients()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("archive recipients: %w", err)
	}
	if len(recipients) == 0 {
		return 0, 0, 0, errors.New("archive recipients: none")
	}
	q := state.AnalyticsExportQuery{EnvironmentID: c.EnvironmentID, From: c.Day, Until: c.Day.AddDate(0, 0, 1),
		Limit: min(api.AnalyticsExportPageRows, api.AnalyticsArchivePartRows)}
	var parts int
	var events, size int64
	for {
		part, last, n, err := a.sealPart(ctx, q, recipients)
		if err != nil {
			return 0, 0, 0, err
		}
		if n == 0 && parts > 0 {
			return parts, events, size, nil
		}
		key := PartKey(prefix, parts)
		if err := a.Objects.PutObject(ctx, key, contentType, bytes.NewReader(part), int64(len(part))); err != nil {
			return 0, 0, 0, fmt.Errorf("put %s: %w", key, err)
		}
		parts, events, size = parts+1, events+int64(n), size+int64(len(part))
		if n < api.AnalyticsArchivePartRows {
			return parts, events, size, nil
		}
		q.AfterID = last
	}
}

// sealPart reads up to api.AnalyticsArchivePartRows events after q.AfterID
// into one sealed gzipped NDJSON part and returns the last id read.
func (a Archiver) sealPart(ctx context.Context, q state.AnalyticsExportQuery, recipients []age.Recipient) ([]byte, int64, int, error) {
	var buf bytes.Buffer
	sealed, err := age.Encrypt(&buf, recipients...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("seal: %w", err)
	}
	zw := gzip.NewWriter(sealed)
	enc := json.NewEncoder(zw)
	n, last := 0, q.AfterID
	for n < api.AnalyticsArchivePartRows {
		q.Limit = min(q.Limit, api.AnalyticsArchivePartRows-n)
		rows, err := a.Events.ExportAnalyticsEvents(ctx, q)
		if err != nil {
			return nil, 0, 0, err
		}
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return nil, 0, 0, fmt.Errorf("encode: %w", err)
			}
		}
		n += len(rows)
		if len(rows) > 0 {
			last = rows[len(rows)-1].ID
			q.AfterID = last
		}
		if len(rows) < q.Limit {
			break
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, 0, fmt.Errorf("gzip: %w", err)
	}
	if err := sealed.Close(); err != nil {
		return nil, 0, 0, fmt.Errorf("seal: %w", err)
	}
	return buf.Bytes(), last, n, nil
}

// expire deletes archived days past their plan's retention, of plans
// without a cold tier and of deleted environments: the parts first, then
// the row and summaries. A failure is logged and skipped.
func (a Archiver) expire(ctx context.Context, now time.Time, retentionDays map[string]int, cold []string) error {
	days, err := a.Store.ExpiredAnalyticsArchiveDays(ctx, now, retentionDays, cold, api.AnalyticsArchiveExpirePerPass)
	if err != nil {
		return err
	}
	for _, d := range days {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, err := deletePrefix(ctx, a.Objects, d.ObjectKey)
		if err == nil {
			err = a.Store.ForgetAnalyticsArchiveDay(ctx, d.EnvironmentID, d.Day)
		}
		if err != nil {
			a.log().WarnContext(ctx, "analytics archive: expire failed", "err", err, "prefix", d.ObjectKey)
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

// Reader opens archived parts.
type Reader struct {
	Objects    Objects
	Identities func() []age.Identity
}

// PartPage is one page read from an archived part.
type PartPage struct {
	Rows []state.AnalyticsExportRow
	// More reports a matching event after Rows in the same part.
	More bool
}

// ReadPart streams an archived part and returns up to limit events with an
// id above afterID, the given name (any when empty) and at in [from, until).
func (r Reader) ReadPart(ctx context.Context, key string, afterID int64, name string, from, until time.Time, limit int) (PartPage, error) {
	if r.Objects == nil || r.Identities == nil {
		return PartPage{}, ErrUnavailable
	}
	body, err := r.Objects.OpenObject(ctx, key)
	if err != nil {
		return PartPage{}, fmt.Errorf("open %s: %w", key, err)
	}
	defer func() { _ = body.Close() }()
	plain, err := age.Decrypt(body, r.Identities()...)
	if err != nil {
		return PartPage{}, fmt.Errorf("unseal %s: %w", key, err)
	}
	zr, err := gzip.NewReader(plain)
	if err != nil {
		return PartPage{}, fmt.Errorf("gunzip %s: %w", key, err)
	}
	dec := json.NewDecoder(bufio.NewReader(zr))
	var page PartPage
	for {
		var row state.AnalyticsExportRow
		if err := dec.Decode(&row); errors.Is(err, io.EOF) {
			return page, nil
		} else if err != nil {
			return PartPage{}, fmt.Errorf("decode %s: %w", key, err)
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
	return deletePrefix(ctx, objects, Prefix+accountID+"/")
}

func deletePrefix(ctx context.Context, objects Objects, prefix string) (int, error) {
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
			Help: "Analytics (environment, day) pairs the cold tier archived (ADR 20261208165344). status is ok or err; an err day keeps its raw events and is retried later.",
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

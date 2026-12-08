package analyticsarchive

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// The download reads archived days from the archive bucket, then the rest
// from Postgres (ADR 20261208165344 §5). Its cursor is opaque: an archived
// page's is "a<day>:<last id>", a Postgres page's the last id.

// ErrUnavailable is a download that reaches archived days on an apid
// without the archive bucket.
var ErrUnavailable = errors.New("analytics archive unavailable on this apid")

// Cursor is a parsed download cursor. Hot is set for a Postgres cursor; Day
// for an archived one; neither for the first page.
type Cursor struct {
	Hot     bool
	Day     time.Time
	AfterID int64
}

// ParseCursor reads a download cursor; ok is false for one this package did
// not write.
func ParseCursor(raw string) (Cursor, bool) {
	if raw == "" {
		return Cursor{}, true
	}
	if rest, ok := strings.CutPrefix(raw, "a"); ok {
		dayRaw, idRaw, ok := strings.Cut(rest, ":")
		day, err := time.Parse(time.DateOnly, dayRaw)
		id, idErr := strconv.ParseInt(idRaw, 10, 64)
		if !ok || err != nil || idErr != nil || id < 0 {
			return Cursor{}, false
		}
		return Cursor{Day: day.UTC(), AfterID: id}, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return Cursor{}, false
	}
	return Cursor{Hot: true, AfterID: id}, true
}

func archivedCursor(day time.Time, afterID int64) string {
	return fmt.Sprintf("a%s:%d", day.Format(time.DateOnly), afterID)
}

// Export reads download pages. A nil Archive reads Postgres only.
type Export struct {
	Archive state.AnalyticsArchiveStore
	Events  Events
	Reader  Reader
}

// Page reads one download page and the next page's cursor, empty after the
// last page. Archived days come first, oldest first; then Postgres in id
// order, skipping rows of archived days that are still being deleted.
func (x Export) Page(ctx context.Context, q state.AnalyticsExportQuery, cur Cursor, now time.Time) ([]state.AnalyticsExportRow, string, error) {
	var rows []state.AnalyticsExportRow
	archived := map[time.Time]bool{}
	if x.Archive != nil && q.From.Before(api.AnalyticsHotStart(now)) {
		days, err := x.Archive.AnalyticsArchiveDays(ctx, q.EnvironmentID, q.From, state.AnalyticsDay(q.Until).AddDate(0, 0, 1))
		if err != nil {
			return nil, "", err
		}
		if len(days) > 0 && x.Reader.Objects == nil {
			return nil, "", ErrUnavailable
		}
		for _, d := range days {
			archived[d.Day] = true
			if cur.Hot || d.Day.Before(cur.Day) {
				continue
			}
			after := int64(0)
			if d.Day.Equal(cur.Day) {
				after = cur.AfterID
			}
			page, err := x.Reader.ReadDay(ctx, d.ObjectKey, after, q.Name, q.From, q.Until, q.Limit-len(rows))
			if err != nil {
				return nil, "", err
			}
			rows = append(rows, page.Rows...)
			if len(rows) == q.Limit {
				return rows, archivedCursor(d.Day, rows[len(rows)-1].ID), nil
			}
		}
	}
	hq := q
	hq.Limit, hq.AfterID = q.Limit-len(rows), 0
	if cur.Hot {
		hq.AfterID = cur.AfterID
	}
	hot, err := x.Events.ExportAnalyticsEvents(ctx, hq)
	if err != nil {
		return nil, "", err
	}
	for _, r := range hot {
		if !archived[state.AnalyticsDay(r.At)] {
			rows = append(rows, r)
		}
	}
	if len(hot) == hq.Limit {
		// A full read has a next page even when archived rows were skipped.
		return rows, strconv.FormatInt(hot[len(hot)-1].ID, 10), nil
	}
	return rows, "", nil
}

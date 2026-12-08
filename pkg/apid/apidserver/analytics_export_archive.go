package apidserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// The download reads archived days from the archive bucket, then newer days
// from Postgres (ADR 20261208165344 §5). Its cursor is opaque: an archived
// page's is "a<day>:<last id>", a Postgres page's the last id.

// analyticsExportCursor is a parsed download cursor. hot is set for a
// Postgres cursor; day for an archived one; neither for the first page.
type analyticsExportCursor struct {
	hot     bool
	day     time.Time
	afterID int64
}

func parseAnalyticsExportCursor(raw string) (analyticsExportCursor, bool) {
	if raw == "" {
		return analyticsExportCursor{}, true
	}
	if rest, ok := strings.CutPrefix(raw, "a"); ok {
		dayRaw, idRaw, ok := strings.Cut(rest, ":")
		day, err := time.Parse(time.DateOnly, dayRaw)
		id, idErr := strconv.ParseInt(idRaw, 10, 64)
		if !ok || err != nil || idErr != nil || id < 0 {
			return analyticsExportCursor{}, false
		}
		return analyticsExportCursor{day: day.UTC(), afterID: id}, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return analyticsExportCursor{}, false
	}
	return analyticsExportCursor{hot: true, afterID: id}, true
}

func archivedExportCursor(day time.Time, afterID int64) string {
	return fmt.Sprintf("a%s:%d", day.Format(time.DateOnly), afterID)
}

// analyticsExportPage reads one download page and the next page's cursor.
func (s *server) analyticsExportPage(ctx context.Context, sources state.AnalyticsSourceStore, q state.AnalyticsExportQuery,
	cur analyticsExportCursor, now time.Time) ([]state.AnalyticsExportRow, string, error) {
	var rows []state.AnalyticsExportRow
	hotFrom := q.From
	if archive, ok := s.store.(state.AnalyticsArchiveStore); ok && q.From.Before(api.AnalyticsHotStart(now)) {
		days, err := archive.AnalyticsArchiveDays(ctx, q.EnvironmentID, q.From, state.AnalyticsDay(q.Until).AddDate(0, 0, 1))
		if err != nil {
			return nil, "", err
		}
		if n := len(days); n > 0 {
			// Days are archived oldest first, so Postgres holds nothing the
			// archive already has after the newest archived day.
			hotFrom = later(hotFrom, days[n-1].Day.AddDate(0, 0, 1))
		}
		for _, d := range days {
			if cur.hot || d.Day.Before(cur.day) {
				continue
			}
			after := int64(0)
			if d.Day.Equal(cur.day) {
				after = cur.afterID
			}
			page, err := s.analyticsArchiveReader().ReadDay(ctx, d.ObjectKey, after, q.Name, q.From, q.Until, q.Limit-len(rows))
			if err != nil {
				return nil, "", err
			}
			rows = append(rows, page.Rows...)
			if len(rows) == q.Limit {
				return rows, archivedExportCursor(d.Day, rows[len(rows)-1].ID), nil
			}
		}
	}
	if !hotFrom.Before(q.Until) {
		return rows, "", nil
	}
	hq := q
	hq.From, hq.Limit, hq.AfterID = hotFrom, q.Limit-len(rows), 0
	if cur.hot {
		hq.AfterID = cur.afterID
	}
	hot, err := sources.ExportAnalyticsEvents(ctx, hq)
	if err != nil {
		return nil, "", err
	}
	rows = append(rows, hot...)
	if len(hot) == hq.Limit {
		return rows, strconv.FormatInt(hot[len(hot)-1].ID, 10), nil
	}
	return rows, "", nil
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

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
// from Postgres (ADR 20261208165344 §5). Its cursor is opaque and carries
// the download's start: days archived before it are read from the archive,
// every other day from Postgres, whose rows of a newly archived day stay
// for api.AnalyticsArchiveDeleteGrace. An archived page's cursor is
// "a<day>:<part>:<last id>:<start>", a Postgres page's "h<last id>:<start>".

// ErrUnavailable is a download that reaches archived days on an apid
// without the archive bucket.
var ErrUnavailable = errors.New("analytics archive unavailable on this apid")

// ErrCursorExpired is a cursor older than a download may run.
var ErrCursorExpired = errors.New("analytics export cursor expired")

// cursorLife is how long a download may run: less than the delete grace,
// so a day archived after it started still has its raw events.
const cursorLife = api.AnalyticsArchiveDeleteGrace - time.Hour

// Cursor is a parsed download cursor. Hot is set for a Postgres cursor;
// Day and Part for an archived one; neither for the first page. Start is
// when the download began, zero on the first page.
type Cursor struct {
	Hot     bool
	Day     time.Time
	Part    int
	AfterID int64
	Start   time.Time
}

// ParseCursor reads a download cursor; ok is false for one this package did
// not write.
func ParseCursor(raw string) (Cursor, bool) {
	if raw == "" {
		return Cursor{}, true
	}
	// A cursor written before the cold tier is the last id alone; it carries
	// on from Postgres, starting the cursor's life now.
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if id < 0 {
			return Cursor{}, false
		}
		return Cursor{Hot: true, AfterID: id}, true
	}
	fields := strings.Split(raw[1:], ":")
	ints := make([]int64, 0, len(fields))
	for _, f := range fields[min(1, len(fields)):] {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n < 0 {
			return Cursor{}, false
		}
		ints = append(ints, n)
	}
	switch {
	case raw[0] == 'a' && len(fields) == 4:
		day, err := time.Parse(time.DateOnly, fields[0])
		if err != nil {
			return Cursor{}, false
		}
		return Cursor{Day: day.UTC(), Part: int(ints[0]), AfterID: ints[1], Start: time.Unix(ints[2], 0).UTC()}, true
	case raw[0] == 'h' && len(fields) == 2:
		id, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || id < 0 {
			return Cursor{}, false
		}
		return Cursor{Hot: true, AfterID: id, Start: time.Unix(ints[0], 0).UTC()}, true
	}
	return Cursor{}, false
}

func (c Cursor) String() string {
	if c.Hot {
		return fmt.Sprintf("h%d:%d", c.AfterID, c.Start.Unix())
	}
	return fmt.Sprintf("a%s:%d:%d:%d", c.Day.Format(time.DateOnly), c.Part, c.AfterID, c.Start.Unix())
}

// Export reads download pages. A nil Archive reads Postgres only.
type Export struct {
	Archive state.AnalyticsArchiveStore
	Events  Events
	Reader  Reader
}

// Page reads one download page and the next page's cursor, empty after the
// last page. Archived days come first, oldest first; then Postgres in id
// order, skipping rows of those archived days.
func (x Export) Page(ctx context.Context, q state.AnalyticsExportQuery, cur Cursor, now time.Time) ([]state.AnalyticsExportRow, string, error) {
	if cur.Start.IsZero() {
		cur.Start = now.UTC().Truncate(time.Second)
	} else if now.Sub(cur.Start) > cursorLife {
		return nil, "", ErrCursorExpired
	}
	var rows []state.AnalyticsExportRow
	archived := map[time.Time]bool{}
	if x.Archive != nil && q.From.Before(api.AnalyticsHotStart(now)) {
		days, err := x.Archive.AnalyticsArchiveDays(ctx, q.EnvironmentID, q.From, state.AnalyticsDay(q.Until).AddDate(0, 0, 1), cur.Start)
		if err != nil {
			return nil, "", err
		}
		for _, d := range days {
			archived[d.Day] = true
		}
		for _, d := range days {
			if cur.Hot || d.Day.Before(cur.Day) {
				continue
			}
			for part := 0; part < d.Parts; part++ {
				after := int64(0)
				if d.Day.Equal(cur.Day) {
					if part < cur.Part {
						continue
					}
					if part == cur.Part {
						after = cur.AfterID
					}
				}
				page, err := x.Reader.ReadPart(ctx, PartKey(d.ObjectKey, part), after, q.Name, q.From, q.Until, q.Limit-len(rows))
				if err != nil {
					return nil, "", err
				}
				rows = append(rows, page.Rows...)
				if len(rows) == q.Limit {
					next := Cursor{Day: d.Day, Part: part, AfterID: rows[len(rows)-1].ID, Start: cur.Start}
					return rows, next.String(), nil
				}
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
		next := Cursor{Hot: true, AfterID: hot[len(hot)-1].ID, Start: cur.Start}
		return rows, next.String(), nil
	}
	return rows, "", nil
}

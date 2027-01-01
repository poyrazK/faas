// adr: 20270101182500 — turning another tool's events into Gregale events.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
)

// insightImportBatchTarget keeps a batch clear of the API's body limit.
const insightImportBatchTarget = api.AnalyticsImportBatchMaxBytes * 3 / 4

// insightImportRules say how a file's events are read. Their digest is the
// import's settings, so a rerun with other rules is refused. Version changes
// whenever the same file and rules would give other batches.
type insightImportRules struct {
	Version          int               `json:"version"`
	Format           string            `json:"format"`
	Events           []string          `json:"events"`
	Names            map[string]string `json:"names"`
	Properties       map[string]string `json:"properties"` // source to key
	CustomerProperty string            `json:"customer_property"`
	ValueProperty    string            `json:"value_property"`
	From             string            `json:"from"`
	Until            string            `json:"until"`
	TimeZone         string            `json:"time_zone"`
}

// insightImportDefaults are the names every import of a format maps. Other
// events whose name starts with $ are the tool's own and are left out.
var (
	insightImportDefaultNames      = map[string]string{"$pageview": insightSetupPageEvent, "$mp_web_page_view": insightSetupPageEvent}
	insightImportDefaultProperties = map[string]map[string]string{
		insightImportPostHog: {"$pathname": "path", "$referring_domain": "referrer",
			"utm_source": "utm_source", "utm_medium": "utm_medium", "utm_campaign": "utm_campaign"},
		insightImportMixpanel: {"current_url_path": "path", "$referring_domain": "referrer",
			"utm_source": "utm_source", "utm_medium": "utm_medium", "utm_campaign": "utm_campaign"},
	}
)

func (r insightImportRules) digest() string {
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// insightImportEventCount is one event of a scan.
type insightImportEventCount struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Events int64  `json:"events"`
}

// insightImportSkipped counts a scan's events that are not imported.
type insightImportSkipped struct {
	OutOfRange   int64 `json:"out_of_range"`
	ToolEvents   int64 `json:"tool_events"`
	NotSelected  int64 `json:"not_selected"`
	Duplicates   int64 `json:"duplicates"`
	BadTime      int64 `json:"bad_time"`
	BadName      int64 `json:"bad_name"`
	NobodyToName int64 `json:"without_user"`
}

// insightImportScan is what an import of the files would send.
type insightImportScan struct {
	Format        string                    `json:"format"`
	Files         int                       `json:"files"`
	Total         int64                     `json:"total"`
	Events        []insightImportEventCount `json:"events"`
	First         *time.Time                `json:"first,omitempty"`
	Last          *time.Time                `json:"last,omitempty"`
	Skipped       insightImportSkipped      `json:"skipped"`
	ValuesSkipped int64                     `json:"values_not_whole"`

	counts map[[2]string]int64
}

// insightImportSource is the files of one import.
type insightImportSource struct {
	paths []string
	rules insightImportRules
	zone  *time.Location
}

// read calls emit for every event to import, and returns what the files held.
func (s *insightImportSource) read(from, until time.Time, emit func(api.InsightImportEvent) error) (insightImportScan, []string, error) {
	scan := insightImportScan{Files: len(s.paths), counts: map[[2]string]int64{}}
	digests, seen := make([]string, 0, len(s.paths)), map[uint64]struct{}{}
	for _, path := range s.paths {
		digest, err := s.readFile(path, from, until, &scan, seen, emit)
		if err != nil {
			return scan, nil, err
		}
		digests = append(digests, digest)
	}
	for k, n := range scan.counts {
		scan.Events = append(scan.Events, insightImportEventCount{Source: k[0], Name: k[1], Events: n})
	}
	slices.SortFunc(scan.Events, func(a, b insightImportEventCount) int {
		if a.Events != b.Events {
			return int(max(min(b.Events-a.Events, 1), -1))
		}
		return strings.Compare(a.Source, b.Source)
	})
	return scan, digests, nil
}

func (s *insightImportSource) readFile(path string, from, until time.Time, scan *insightImportScan, seen map[uint64]struct{}, emit func(api.InsightImportEvent) error) (string, error) {
	f, err := openInsightImportFile(path, s.rules.Format, s.zone)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.file.Close() }()
	if scan.Format != "" && scan.Format != f.format {
		return "", fmt.Errorf("%s is %s and the other files are %s; import each tool's files by themselves", path, f.format, scan.Format)
	}
	scan.Format = f.format
	for {
		rec, err := f.next()
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(f.digest.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
		e, ok := s.event(f.format, rec, from, until, scan, seen)
		if !ok {
			continue
		}
		scan.add(rec.event, e)
		if emit != nil {
			if err := emit(e); err != nil {
				return "", err
			}
		}
	}
}

func (scan *insightImportScan) add(source string, e api.InsightImportEvent) {
	scan.Total++
	scan.counts[[2]string{source, e.Name}]++
	at := e.At
	if scan.First == nil || at.Before(*scan.First) {
		scan.First = &at
	}
	if scan.Last == nil || at.After(*scan.Last) {
		scan.Last = &at
	}
}

// event is rec as a Gregale event; false when it is not imported.
func (s *insightImportSource) event(format string, rec insightImportRecord, from, until time.Time, scan *insightImportScan, seen map[uint64]struct{}) (api.InsightImportEvent, bool) {
	skipped := &scan.Skipped
	name, mapped := s.rules.Names[rec.event]
	switch {
	case len(s.rules.Events) > 0 && !slices.Contains(s.rules.Events, rec.event):
		skipped.NotSelected++
		return api.InsightImportEvent{}, false
	case !mapped && strings.HasPrefix(rec.event, "$") && len(s.rules.Events) == 0:
		skipped.ToolEvents++
		return api.InsightImportEvent{}, false
	case rec.badTime:
		skipped.BadTime++
		return api.InsightImportEvent{}, false
	case rec.at.Before(from) || !rec.at.Before(until):
		skipped.OutOfRange++
		return api.InsightImportEvent{}, false
	}
	if !mapped {
		name = insightImportName(rec.event)
	}
	if strings.HasPrefix(name, api.AnalyticsPlatformEventPrefix) {
		skipped.ToolEvents++
		return api.InsightImportEvent{}, false
	}
	if !flags.ValidEventName(name) {
		skipped.BadName++
		return api.InsightImportEvent{}, false
	}
	e := api.InsightImportEvent{Name: name, At: rec.at, Subject: insightImportSubject(rec.subject), CustomerID: rec.customerID, CustomerRef: rec.customerRef}
	if s.rules.CustomerProperty != "" {
		e.CustomerRef = insightImportText(rec.props[s.rules.CustomerProperty])
	}
	if e.Subject == "" && e.CustomerID == "" && e.CustomerRef == "" {
		skipped.NobodyToName++
		return api.InsightImportEvent{}, false
	}
	if rec.key != 0 {
		if _, dup := seen[rec.key]; dup {
			skipped.Duplicates++
			return api.InsightImportEvent{}, false
		}
		seen[rec.key] = struct{}{}
	}
	var whole bool
	if e.Value, whole = s.value(rec); !whole {
		scan.ValuesSkipped++
	}
	e.Properties = s.properties(format, rec.props)
	return e, true
}

// value is the event's value, and false when it has one that is not a whole
// number: rounding an amount of money would falsify sums.
func (s *insightImportSource) value(rec insightImportRecord) (int64, bool) {
	raw := rec.value
	if s.rules.ValueProperty != "" {
		raw = rec.props[s.rules.ValueProperty]
	}
	text := strings.TrimSpace(insightImportText(raw))
	if text == "" {
		return 0, true
	}
	if n, err := strconv.ParseInt(strings.TrimSuffix(text, ".0"), 10, 64); err == nil && n <= api.FlagEventMaxAbsValue && n >= -api.FlagEventMaxAbsValue {
		return n, true
	}
	return 0, false
}

func (s *insightImportSource) properties(format string, props map[string]any) map[string]string {
	out := map[string]string{}
	keep := func(source, key string) {
		v := strings.ReplaceAll(strings.ToValidUTF8(insightImportText(props[source]), ""), "\x00", "")
		if len(v) > api.AnalyticsPropertyValueMaxBytes {
			v = strings.ToValidUTF8(v[:api.AnalyticsPropertyValueMaxBytes], "")
		}
		if v != "" && v != "$direct" {
			out[key] = v
		}
	}
	if format == insightImportGregale || format == insightImportCSV {
		if len(s.rules.Properties) == 0 {
			for _, source := range slices.Sorted(maps.Keys(props)) {
				if key := insightImportKeyName(source); insights.ValidPropertyKey(key) && len(out) < api.AnalyticsEventMaxProperties {
					keep(source, key)
				}
			}
			return out
		}
	} else {
		for source, key := range insightImportDefaultProperties[format] {
			keep(source, key)
		}
	}
	for _, source := range slices.Sorted(maps.Keys(s.rules.Properties)) {
		keep(source, s.rules.Properties[source])
	}
	return out
}

// insightImportSubject keeps a user's identifier. One that Gregale's own
// tracking would refuse is replaced by its digest, so the user still counts
// once.
func insightImportSubject(id string) string {
	if id == "" || (flags.ValidSubjectID(id) && len(id) <= api.AnalyticsSubjectMaxBytes) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "imported-" + hex.EncodeToString(sum[:16])
}

// insightImportName is an event's name here: its own when it is valid, else
// its snake case.
func insightImportName(source string) string {
	if flags.ValidEventName(source) {
		return source
	}
	return insightImportSnake(source)
}

func insightImportKeyName(source string) string {
	if insights.ValidPropertyKey(source) {
		return source
	}
	return insightImportSnake(source)
}

// insightImportSnake turns "Sign Up" and "OrderCompleted" into sign_up and
// order_completed.
func insightImportSnake(source string) string {
	var b strings.Builder
	prev := ' '
	for _, r := range source {
		switch {
		case r >= 'A' && r <= 'Z':
			if unicode.IsLower(prev) || unicode.IsDigit(prev) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			if s := b.String(); s != "" && s[len(s)-1] != '_' {
				b.WriteByte('_')
			}
		}
		prev = r
	}
	name := strings.TrimLeft(strings.Trim(b.String(), "_"), "0123456789_")
	return strings.TrimRight(name[:min(len(name), 64)], "_")
}

// identify orders the files by their content's digests and returns the digest
// of them all, so the same files named in another order are the same import.
func (s *insightImportSource) identify(digests []string) (string, error) {
	byDigest := map[string]string{}
	for i, d := range digests {
		if other, ok := byDigest[d]; ok {
			return "", fmt.Errorf("%s and %s have the same content; name the file once", other, s.paths[i])
		}
		byDigest[d] = s.paths[i]
	}
	s.paths = s.paths[:0:0]
	slices.Sort(digests)
	for _, d := range digests {
		s.paths = append(s.paths, byDigest[d])
	}
	sum := sha256.Sum256([]byte(strings.Join(digests, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

func insightImportLabel(paths []string) string {
	label := strings.ToValidUTF8(filepath.Base(paths[0]), "")
	if r := []rune(label); len(r) > 100 {
		label = string(r[:100])
	}
	if len(paths) > 1 {
		label += fmt.Sprintf(" and %d more", len(paths)-1)
	}
	return label
}

// insightImportBatches groups events into batches. The same events always
// give the same batches, which is what makes a stopped import resumable.
type insightImportBatches struct {
	send   func(events []api.InsightImportEvent, last bool) error
	events []api.InsightImportEvent
	bytes  int
}

func (b *insightImportBatches) add(e api.InsightImportEvent) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(b.events) == api.AnalyticsImportBatchMaxEvents || (len(b.events) > 0 && b.bytes+len(raw)+1 > insightImportBatchTarget) {
		if err := b.send(b.events, false); err != nil {
			return err
		}
		b.events, b.bytes = b.events[:0], 0
	}
	b.events = append(b.events, e)
	b.bytes += len(raw) + 1
	return nil
}

func (b *insightImportBatches) finish() error { return b.send(b.events, true) }

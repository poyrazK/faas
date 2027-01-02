package packagefirewall

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// FeedURL is OSV's public export, which carries OpenSSF's
// malicious-packages reports (Apache-2.0) as MAL-* records.
const FeedURL = "https://osv-vulnerabilities.storage.googleapis.com"

const (
	feedArchiveMaxBytes = 2 << 30
	feedIndexMaxBytes   = 128 << 20
	feedRecordMaxBytes  = 8 << 20
	// feedChangesMax is how many changed reports are fetched one by one;
	// more than that is read from the archive.
	feedChangesMax = 500
	// feedKeepMin is the share of reports a new list must keep: an export
	// that lost half of them is broken, and the last good list stays.
	feedKeepMin = 0.5
)

// feedEcosystems are OSV's directory names.
var feedEcosystems = map[Ecosystem]string{NPM: "npm", PyPI: "PyPI"}

var malID = regexp.MustCompile(`^MAL-[0-9]{4}-[0-9]{1,9}$`)

// Feed keeps the malware list on disk current. It runs apart from the
// gateway's proxy, which only reads the finished file (ListFile): the first
// refresh unpacks a large archive.
type Feed struct {
	BaseURL string
	// Path is the list.
	Path   string
	Client *http.Client
	Now    func() time.Time

	known map[string]Advisory
}

type feedHeader struct {
	Version int       `json:"version"`
	Updated time.Time `json:"updated"`
	Count   int       `json:"count"`
}

// readList gives each report in the file at path to use. A missing file is
// os.ErrNotExist.
func readList(path string, use func(Advisory)) (feedHeader, error) {
	file, err := os.Open(path) //nolint:forbidigo // the daemon's own state file, from its configuration
	if err != nil {
		return feedHeader{}, err
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(bufio.NewReader(file))
	if err != nil {
		return feedHeader{}, fmt.Errorf("packagefirewall: malware list: %w", err)
	}
	dec := json.NewDecoder(gz)
	var h feedHeader
	if err := dec.Decode(&h); err != nil {
		return feedHeader{}, fmt.Errorf("packagefirewall: malware list: %w", err)
	}
	if h.Version != 1 {
		return feedHeader{}, fmt.Errorf("packagefirewall: malware list: unknown version %d", h.Version)
	}
	n := 0
	for {
		var a Advisory
		err := dec.Decode(&a)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return feedHeader{}, fmt.Errorf("packagefirewall: malware list: %w", err)
		}
		n++
		use(a)
	}
	if n != h.Count {
		return feedHeader{}, fmt.Errorf("packagefirewall: malware list: %d of %d reports", n, h.Count)
	}
	return h, nil
}

// ListFile is the list as a running proxy reads it.
type ListFile struct {
	Path string

	current atomic.Pointer[List]
	read    time.Time // the file's modification time when last read
}

// List is the current list, or nil before one is loaded.
func (f *ListFile) List() *List { return f.current.Load() }

// Reload reads the file if it changed. On an error, a missing file included,
// the last list stays. It must not run twice at once.
func (f *ListFile) Reload() (changed bool, err error) {
	fi, err := os.Stat(f.Path) //nolint:forbidigo // the daemon's own state file, from its configuration
	if err != nil {
		return false, err
	}
	if fi.ModTime().Equal(f.read) {
		return false, nil
	}
	l := &List{pkgs: map[string][]listed{}}
	h, err := readList(f.Path, l.add)
	if err != nil {
		return false, err
	}
	l.Updated = h.Updated
	f.current.Store(l)
	f.read = fi.ModTime()
	return true, nil
}

// Refresh brings the list up to date with the source and reports how many
// malware reports it holds. An error leaves the file as it was.
func (f *Feed) Refresh(ctx context.Context) (int, error) {
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	f.known = map[string]Advisory{}
	if _, err := readList(f.Path, func(a Advisory) { f.known[a.ID] = a }); err != nil {
		// A damaged list is made again from nothing.
		clear(f.known)
	}
	started, next := now(), map[string]Advisory{}
	for _, eco := range []Ecosystem{NPM, PyPI} {
		if err := f.refresh(ctx, eco, next); err != nil {
			return 0, fmt.Errorf("packagefirewall: refresh %s malware reports: %w", eco, err)
		}
	}
	return len(next), f.save(next, started)
}

// refresh adds eco's current reports to next, fetching only changed ones.
func (f *Feed) refresh(ctx context.Context, eco Ecosystem, next map[string]Advisory) error {
	dir := feedEcosystems[eco]
	current, err := f.index(ctx, dir)
	if err != nil {
		return err
	}
	// Each ecosystem by itself: npm's reports are most of the list, and would
	// hide that PyPI's are gone.
	had := 0
	for _, a := range f.known {
		if slices.ContainsFunc(a.Packages, func(p Affected) bool { return p.Ecosystem == eco }) {
			had++
		}
	}
	if len(current) == 0 || float64(len(current)) < feedKeepMin*float64(had) {
		return fmt.Errorf("the source has %d reports, the list %d; keeping the list", len(current), had)
	}
	var changed []string
	for id, modified := range current {
		if a, ok := f.known[id]; ok && !a.Modified.Before(modified) {
			next[id] = a
		} else {
			changed = append(changed, id)
		}
	}
	if len(changed) > feedChangesMax {
		if err := f.archive(ctx, dir, next); err != nil {
			return err
		}
		got := 0
		for id := range current {
			if _, ok := next[id]; ok {
				got++
			}
		}
		if float64(got) < feedKeepMin*float64(len(current)) {
			return fmt.Errorf("the archive has %d of %d reports; keeping the list", got, len(current))
		}
		return nil
	}
	for _, id := range changed {
		body, err := f.get(ctx, dir+"/"+id+".json")
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(body, feedRecordMaxBytes))
		_ = body.Close()
		if err != nil {
			return err
		}
		if err := add(next, raw, current[id]); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
	}
	return nil
}

func (f *Feed) get(ctx context.Context, path string) (io.ReadCloser, error) {
	base := f.BaseURL
	if base == "" {
		base = FeedURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	client := f.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", path, resp.Status)
	}
	return resp.Body, nil
}

// index is each malware report's last change.
func (f *Feed) index(ctx context.Context, dir string) (map[string]time.Time, error) {
	body, err := f.get(ctx, dir+"/modified_id.csv")
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	limited := &io.LimitedReader{R: body, N: feedIndexMaxBytes}
	r := csv.NewReader(limited)
	r.FieldsPerRecord, r.ReuseRecord = 2, true
	out := map[string]time.Time{}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if !malID.MatchString(rec[1]) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, rec[0])
		if err != nil {
			return nil, err
		}
		out[strings.Clone(rec[1])] = at
	}
	if limited.N == 0 {
		return nil, errors.New("modified_id.csv is too large")
	}
	return out, nil
}

// archive reads every malware report from the ecosystem's archive, through a
// temporary file beside the list.
func (f *Feed) archive(ctx context.Context, dir string, next map[string]Advisory) error {
	body, err := f.get(ctx, dir+"/all.zip")
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".malware-*.zip")
	if err != nil {
		return err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(body, feedArchiveMaxBytes+1))
	if err != nil {
		return err
	}
	if n > feedArchiveMaxBytes {
		return errors.New("all.zip is too large")
	}
	z, err := zip.NewReader(tmp, n)
	if err != nil {
		return err
	}
	for _, member := range z.File {
		if !malID.MatchString(strings.TrimSuffix(member.Name, ".json")) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := member.Open()
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(r, feedRecordMaxBytes))
		_ = r.Close()
		if err != nil {
			return err
		}
		if err := add(next, raw, time.Time{}); err != nil {
			return fmt.Errorf("%s: %w", member.Name, err)
		}
	}
	return nil
}

type osvRecord struct {
	ID        string     `json:"id"`
	Modified  time.Time  `json:"modified"`
	Withdrawn *time.Time `json:"withdrawn"`
	Affected  []struct {
		Package struct {
			Name      string `json:"name"`
			Ecosystem string `json:"ecosystem"`
		} `json:"package"`
		Versions []string `json:"versions"`
		Ranges   []struct {
			Type   string `json:"type"`
			Events []struct {
				Introduced   string `json:"introduced"`
				Fixed        string `json:"fixed"`
				LastAffected string `json:"last_affected"`
			} `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

// add puts one OSV record in next. A withdrawn one is kept with no packages,
// so it is not fetched again. indexed is when the source's index says it
// changed, which can be later than the record says.
func add(next map[string]Advisory, raw []byte, indexed time.Time) error {
	var rec osvRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return err
	}
	if !malID.MatchString(rec.ID) {
		return fmt.Errorf("unexpected report %q", clip(rec.ID))
	}
	a := Advisory{ID: rec.ID, Modified: rec.Modified}
	if indexed.After(a.Modified) {
		a.Modified = indexed
	}
	if rec.Withdrawn == nil {
		for _, af := range rec.Affected {
			p := Affected{Name: af.Package.Name, Versions: af.Versions}
			for eco, dir := range feedEcosystems {
				if af.Package.Ecosystem == dir {
					p.Ecosystem = eco
				}
			}
			if p.Ecosystem == "" {
				continue
			}
			for _, r := range af.Ranges {
				if r.Type != "SEMVER" && r.Type != "ECOSYSTEM" {
					continue
				}
				var open *Range
				closeRange := func() {
					if open == nil {
						return
					}
					switch {
					case *open == Range{}:
						p.All = true
					case p.Ecosystem == NPM:
						p.Ranges = append(p.Ranges, *open)
						// PyPI reports list the versions a bounded range covers.
					}
					open = nil
				}
				for _, ev := range r.Events {
					switch {
					case ev.Introduced != "":
						closeRange()
						open = &Range{Introduced: ev.Introduced}
						if ev.Introduced == "0" {
							open.Introduced = ""
						}
					case open != nil && ev.Fixed != "":
						open.Fixed = ev.Fixed
						closeRange()
					case open != nil && ev.LastAffected != "":
						open.Last = ev.LastAffected
						closeRange()
					}
				}
				closeRange()
			}
			if p.All {
				p.Versions, p.Ranges = nil, nil
			}
			a.Packages = append(a.Packages, p)
		}
	}
	next[a.ID] = a
	return nil
}

// save replaces the list on disk.
func (f *Feed) save(known map[string]Advisory, updated time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".malware-*.list")
	if err != nil {
		return err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	gz := gzip.NewWriter(tmp)
	enc := json.NewEncoder(gz)
	if err := enc.Encode(feedHeader{Version: 1, Updated: updated, Count: len(known)}); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(known)) {
		if err := enc.Encode(known[id]); err != nil {
			return err
		}
	}
	if err := errors.Join(gz.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.Path)
}

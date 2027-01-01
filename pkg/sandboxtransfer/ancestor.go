package sandboxtransfer

// What two sandboxes last had in common. It is read from two kinds of
// records, which the sandboxes keep themselves so that any client finds them:
//
//   - A pair record, written to both sandboxes after each transfer, holds
//     what the two then agreed on.
//   - A fork point holds the workspace a fork started with. The fork's guest
//     writes it when it is restored (guest/init/sandbox_fork_point.go); for
//     guests that do not, a client marks the source just before it forks it
//     (MarkFork), and every fork takes the mark along. A fork and its source,
//     or two forks, find the state they started from.
//
// Records live in directories named as a sync's staging directory, which
// every release of the guest leaves out of syncs, archives and diffs. A fork
// or a checkpoint carries them, and they stay true there: a state that a
// sandbox had is also one its forks had.
//
// Clocks do not order them: laptops, gateways and guests write them. Two
// sandboxes transfer only after both exist, so a pair record is always newer
// than a fork point, and a sandbox lists its fork points newest first.
//
// A record is its sandbox's word, but it can claim that a file was agreed on
// only by the hash of its contents.

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func pairDir(own, peer End) string { return wsync.PairRecordDir(own.Dir, peer.SandboxID, peer.Dir) }

// common is the newest state both directories came from.
type common struct {
	// pair is the record of the last transfer, or nil.
	pair *wsync.Record
	// at answers what both sandboxes had at a path of /workspace; dir is the
	// transferred directory. files are the paths it may know.
	at    func(p string) (wsync.Entry, known)
	files []string
	// dirs are the empty directories both had.
	dirs []string
	dir  string
}

// known is what a record says of a path.
type known int

const (
	unsure known = iota // it may have had it
	absent
	present
)

// ancestor answers the newest state both directories came from, or nil.
func ancestor(ctx context.Context, client *api.Client, o Options) *common {
	var pair *wsync.Record
	for _, side := range [][2]End{{o.To, o.From}, {o.From, o.To}} {
		own, peer := side[0], side[1]
		ofPeer := func(r wsync.Record) bool { return r.SandboxID == peer.SandboxID }
		for _, r := range readRecords(ctx, client, own, pairDir(own, peer), o.MaxEntries, ofPeer) {
			// One transfer writes both sides' records with one clock.
			if ofPeer(r) && (pair == nil || r.At > pair.At) {
				pair = &r
			}
		}
	}
	if pair != nil {
		return &common{pair: pair}
	}
	// A fork point is of all of /workspace, so it says nothing of two
	// different directories.
	if o.From.Dir != o.To.Dir {
		return nil
	}
	ends := [2]End{o.To, o.From}
	var names [2][]wsync.Record
	for i, end := range ends {
		names[i] = readRecords(ctx, client, end, wsync.ForkRecordDir, o.MaxEntries, func(wsync.Record) bool { return false })
	}
	picked := pickPoints(names, [2]string{o.To.SandboxID, o.From.SandboxID})
	var starts [3]*start
	for i, end := range ends {
		want := map[string]bool{}
		for _, p := range picked {
			if p.side == i {
				want[p.id] = true
			}
		}
		if len(want) == 0 {
			continue
		}
		for _, r := range readRecords(ctx, client, end, wsync.ForkRecordDir, o.MaxEntries, func(r wsync.Record) bool { return want[r.ID] }) {
			for k, p := range picked {
				if p.side == i && p.id == r.ID {
					starts[k] = newStart(r)
				}
			}
		}
	}
	c := &common{dir: o.To.Dir}
	for k := range picked {
		if starts[k] == nil {
			return nil // changed while it was read
		}
		for p := range starts[k].files {
			c.files = append(c.files, p)
		}
	}
	switch len(picked) {
	case 0:
		return nil
	case 1:
		c.at, c.dirs = starts[0].at, starts[0].empty
	default:
		c.at = func(p string) (wsync.Entry, known) { return agreed(p, starts[0], starts[1], starts[2]) }
		both := make(map[string]bool, len(starts[1].empty))
		for _, p := range starts[1].empty {
			both[p] = true
		}
		c.dirs = slices.DeleteFunc(slices.Clone(starts[0].empty), func(p string) bool { return !both[p] })
	}
	return c
}

// picked is a fork point to use, and the side that holds it.
type picked struct {
	id   string
	side int
}

// pickPoints chooses among both sandboxes' fork points, each list newest
// first: one that a sandbox started with as a fork of the other; or else, of
// the nearest session both descend from, what each started with, and then
// the newest state of that session that both hold.
func pickPoints(points [2][]wsync.Record, ids [2]string) []picked {
	for i, own := range points {
		for _, r := range own {
			if r.SandboxID == ids[1-i] {
				return []picked{{r.ID, i}}
			}
		}
	}
	for _, r := range points[0] {
		i := slices.IndexFunc(points[1], func(q wsync.Record) bool { return q.SandboxID == r.SandboxID })
		if i < 0 {
			continue
		}
		if points[1][i].ID == r.ID {
			return []picked{{r.ID, 0}}
		}
		out := []picked{{r.ID, 0}, {points[1][i].ID, 1}}
		for _, m := range points[0] {
			if m.SandboxID == r.SandboxID && slices.ContainsFunc(points[1], func(q wsync.Record) bool { return q.ID == m.ID }) {
				return append(out, picked{m.ID, 0})
			}
		}
		return out
	}
	return nil
}

// start is a fork point to look paths up in.
type start struct {
	files wsync.Index
	// empty are the directories known to have been empty.
	empty []string
	// unknown are the files it is unsure of; dirs says of the directories
	// known to have existed whether they may have held more.
	unknown map[string]bool
	dirs    map[string]bool
}

func newStart(r wsync.Record) *start {
	s := &start{files: wsync.NewIndex(r.Entries), empty: r.Dirs, unknown: map[string]bool{}, dirs: map[string]bool{".": false}}
	exists := func(p string) {
		for d := path.Dir(p); !s.has(d); d = path.Dir(d) {
			s.dirs[d] = false
		}
	}
	for _, e := range r.Entries {
		exists(e.Path)
	}
	for _, d := range r.Dirs {
		exists(d)
		s.dirs[d] = false
	}
	for _, p := range r.Unknown {
		s.unknown[p] = true
		exists(p)
	}
	for _, d := range r.UnknownDirs {
		exists(d)
		s.dirs[d] = true
	}
	return s
}

func (s *start) has(dir string) bool { _, ok := s.dirs[dir]; return ok }

// at answers absent only when the nearest directory above p that existed is
// known to have held no more than the record lists.
func (s *start) at(p string) (wsync.Entry, known) {
	if e, ok := s.files[p]; ok {
		return e, present
	}
	d := path.Dir(p)
	for !s.has(d) {
		d = path.Dir(d)
	}
	if s.unknown[p] || s.dirs[d] {
		return wsync.Entry{}, unsure
	}
	return wsync.Entry{}, absent
}

// agreed is what two forks of one session had in common at p: what both
// started with, or, where the session changed it between the forks, what it
// was in the older state that both hold.
func agreed(p string, a, b, older *start) (wsync.Entry, known) {
	x, kx := a.at(p)
	y, ky := b.at(p)
	if kx == ky && (kx == absent || kx == present && x.Version() == y.Version()) {
		return x, kx
	}
	if older != nil {
		return older.at(p)
	}
	return wsync.Entry{}, unsure
}

// unknownHash is no file's hash: the version of a file whose common state is
// not known. A plan then sees it as changed in both.
var unknownHash = strings.Repeat("0", 64)

// base is the common state as an index of the transferred directory. A path
// that only one side has, and that both may have had, is in it with a version
// neither has: one of them made it or the other deleted it.
func (c *common) base(ours, theirs wsync.Index) wsync.Index {
	switch {
	case c == nil:
		return wsync.Index{}
	case c.pair != nil:
		return wsync.NewIndex(c.pair.Entries)
	}
	out := wsync.Index{}
	add := func(p string) {
		e, k := c.at(path.Join(c.dir, p))
		_, mine := ours[p]
		_, yours := theirs[p]
		switch {
		case k == present:
			e.Path = p
			out[p] = e
		case k == unsure && mine != yours:
			out[p] = wsync.Entry{Path: p, Type: wsync.TypeFile, Hash: unknownHash}
		}
	}
	for _, idx := range []wsync.Index{ours, theirs} {
		for p := range idx {
			add(p)
		}
	}
	for _, p := range c.files {
		if rest, ok := below(p, c.dir); ok {
			add(rest)
		}
	}
	return out
}

// baseDirs are the empty directories of the common state. One that is not
// known is not listed, so that it is at worst made again.
func (c *common) baseDirs() []string {
	if c == nil {
		return nil
	}
	if c.pair != nil {
		return c.pair.Dirs
	}
	var out []string
	for _, p := range c.dirs {
		if rest, ok := below(p, c.dir); ok {
			out = append(out, rest)
		}
	}
	return out
}

// below is p relative to dir, when it is in it.
func below(p, dir string) (string, bool) {
	if dir == "." {
		return p, true
	}
	return strings.CutPrefix(p, dir+"/")
}

// MarkFork records a running session's workspace just before it is forked.
// A file written between the two is at worst reported as a conflict later.
func MarkFork(ctx context.Context, client *api.Client, id, token string, maxEntries int) error {
	all := End{SandboxID: id, Token: token, Dir: "."}
	// The fork waits for this, and each request is a round trip: those that
	// do not need one another's answer run at once.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	older := make(chan []wsync.Record, 1)
	go func() { older <- readRecords(ctx, client, all, wsync.ForkRecordDir, maxEntries, nil) }()
	t, _, err := readSource(ctx, client, all, maxEntries)
	if err != nil {
		return err
	}
	points := append([]wsync.Record{newRecord(id, t.files, emptyDirs(t.dirs))}, <-older...)
	return writeRecords(ctx, client, all, wsync.ForkRecordDir, wsync.KeepForkPoints(points))
}

// emptyDirs are the directories that are empty, not only without files a
// sync takes.
func emptyDirs(dirs wsync.Dirs) []string {
	return slices.DeleteFunc(dirs.List(), func(p string) bool { return dirs[p] })
}

func newRecord(sandboxID string, idx wsync.Index, dirs []string) wsync.Record {
	r := wsync.Record{Dirs: dirs, ID: uuid.NewString(), SandboxID: sandboxID, At: time.Now().UnixMilli(), Entries: make([]wsync.Entry, 0, len(idx))}
	for _, e := range idx {
		r.Entries = append(r.Entries, e)
	}
	slices.SortFunc(r.Entries, func(a, b wsync.Entry) int { return strings.Compare(a.Path, b.Path) })
	return r
}

// keepPair records in both sandboxes what they now agree on, and the small
// texts of it that are known here, for merging the next edits.
func keepPair(ctx context.Context, client *api.Client, o Options, agreed wsync.Index, dirs []string, texts *wsync.Texts) error {
	live := map[string]bool{}
	for _, e := range agreed {
		live[e.Hash] = true
	}
	for hash := range secretHashes(agreed) {
		delete(live, hash)
	}
	for hash, data := range readTextsFile(ctx, client, o.To, pairDir(o.To, o.From)) {
		if live[hash] {
			texts.Add(hash, data)
		}
	}
	var kept []byte
	if len(texts.Map()) > 0 {
		var err error
		if kept, err = wsync.EncodeTexts(texts.Map()); err != nil {
			return err
		}
	}
	r := newRecord("", agreed, dirs)
	var errs []error
	for _, side := range [][2]End{{o.To, o.From}, {o.From, o.To}} {
		own, peer := side[0], side[1]
		dir := pairDir(own, peer)
		if kept != nil {
			errs = append(errs, writeRecordFile(ctx, client, own, dir, wsync.TextsFile, kept))
		}
		r.SandboxID = peer.SandboxID
		errs = append(errs, writeRecords(ctx, client, own, dir, []wsync.Record{r}))
	}
	return errors.Join(errs...)
}

// secretHashes are the contents that no record keeps, whatever other file
// holds them too.
func secretHashes(indexes ...wsync.Index) map[string]bool {
	out := map[string]bool{}
	for _, idx := range indexes {
		for p, e := range idx {
			if wsync.SecretFile(p) {
				out[e.Hash] = true
			}
		}
	}
	return out
}

// recordFileBytes bounds a RecordFile as it is stored.
const recordFileBytes = 32 << 20

// readRecords answers a sandbox's records in dir; none when they are
// missing, damaged or larger than records of maxEntries files get. Those
// that keep does not pick come without their files.
func readRecords(ctx context.Context, client *api.Client, end End, dir string, maxEntries int, keep func(wsync.Record) bool) []wsync.Record {
	end.Dir = dir
	files, err := readFiles(ctx, client, end, []string{wsync.RecordFile}, recordFileBytes)
	if err != nil || files[wsync.RecordFile] == nil {
		return nil
	}
	limits := wsync.RecordLimits{Entries: maxEntries, Bytes: int64(wsync.MaxForkPoints) * int64(maxEntries) * 512}
	return wsync.DecodeRecords(files[wsync.RecordFile], limits, keep)
}

func writeRecords(ctx context.Context, client *api.Client, end End, dir string, records []wsync.Record) error {
	data, err := wsync.EncodeRecords(records)
	if err != nil {
		return err
	}
	ignore := make(chan error, 1)
	go func() {
		ignore <- writeRecordFile(ctx, client, end, dir, wsync.RecordIgnoreFile, []byte(wsync.RecordIgnore))
	}()
	err = writeRecordFile(ctx, client, end, dir, wsync.RecordFile, data)
	return errors.Join(<-ignore, err)
}

func writeRecordFile(ctx context.Context, client *api.Client, end End, dir, name string, data []byte) error {
	_, err := client.WriteSandboxFile(ctx, end.SandboxID, end.Token, path.Join("/workspace", dir, name), data, true)
	return err
}

// readTexts answers the wanted contents, by hash, that the sandboxes'
// records hold.
func readTexts(ctx context.Context, client *api.Client, o Options, want map[string]bool) map[string][]byte {
	out := map[string][]byte{}
	for _, at := range []struct {
		end End
		dir string
	}{{o.To, pairDir(o.To, o.From)}, {o.From, pairDir(o.From, o.To)}, {o.From, wsync.ForkRecordDir}, {o.To, wsync.ForkRecordDir}} {
		if len(out) == len(want) {
			break
		}
		for hash, data := range readTextsFile(ctx, client, at.end, at.dir) {
			if want[hash] {
				out[hash] = data
			}
		}
	}
	return out
}

func readTextsFile(ctx context.Context, client *api.Client, end End, dir string) map[string][]byte {
	end.Dir = dir
	files, err := readFiles(ctx, client, end, []string{wsync.TextsFile}, 2*wsync.RecordTextsMaxBytes)
	if err != nil || files[wsync.TextsFile] == nil {
		return nil
	}
	return wsync.DecodeTexts(files[wsync.TextsFile])
}

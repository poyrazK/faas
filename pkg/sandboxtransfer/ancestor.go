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
// sandbox had is also one its forks had. Of several, the newest is used.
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

// ancestor answers the newest state both directories came from.
func ancestor(ctx context.Context, client *api.Client, o Options) (wsync.Index, []string, bool) {
	var newest wsync.Record
	take := func(r wsync.Record) {
		if newest.ID == "" || r.At > newest.At {
			newest = r
		}
	}
	sides := [][2]End{{o.To, o.From}, {o.From, o.To}}
	for _, side := range sides {
		own, peer := side[0], side[1]
		for _, r := range readRecords(ctx, client, own, pairDir(own, peer), o.MaxEntries) {
			if r.SandboxID == peer.SandboxID {
				take(r)
			}
		}
	}
	// A fork point is of all of /workspace, so it says nothing of two
	// different directories.
	if o.From.Dir == o.To.Dir {
		points := [2][]wsync.Record{readRecords(ctx, client, o.To, wsync.ForkRecordDir, o.MaxEntries), readRecords(ctx, client, o.From, wsync.ForkRecordDir, o.MaxEntries)}
		for _, r := range commonPoints(points, [2]string{o.To.SandboxID, o.From.SandboxID}) {
			r.Entries, r.Dirs = under(r.Entries, o.To.Dir), dirsUnder(r.Dirs, o.To.Dir)
			take(r)
		}
	}
	return wsync.NewIndex(newest.Entries), newest.Dirs, newest.ID != ""
}

// commonPoints are the fork points that say what both sandboxes had: one
// taken of the other, one both hold, and what two forks of a third session
// each started with where the two agree.
func commonPoints(points [2][]wsync.Record, ids [2]string) []wsync.Record {
	var out []wsync.Record
	for i, own := range points {
		for _, r := range own {
			if r.SandboxID == ids[1-i] {
				out = append(out, r)
			}
		}
	}
	for _, r := range points[0] {
		if slices.ContainsFunc(points[1], func(q wsync.Record) bool { return q.ID == r.ID }) {
			out = append(out, r)
			continue
		}
		// Each fork's own point, the newest of their source.
		if i := slices.IndexFunc(points[1], func(q wsync.Record) bool { return q.SandboxID == r.SandboxID }); i >= 0 {
			out = append(out, agreed(r, points[1][i]))
		}
	}
	return out
}

// agreed is what two states of one session have in common. The session had
// each file it lists when either fork was made, so both came from it.
func agreed(a, b wsync.Record) wsync.Record {
	other := wsync.NewIndex(b.Entries)
	out := wsync.Record{ID: a.ID, SandboxID: a.SandboxID, At: min(a.At, b.At)}
	for _, e := range a.Entries {
		if version(other, e.Path) == e.Version() {
			out.Entries = append(out.Entries, e)
		}
	}
	dirs := make(map[string]bool, len(b.Dirs))
	for _, p := range b.Dirs {
		dirs[p] = true
	}
	for _, p := range a.Dirs {
		if dirs[p] {
			out.Dirs = append(out.Dirs, p)
		}
	}
	return out
}

// under are the entries below dir, relative to it.
func under(entries []wsync.Entry, dir string) []wsync.Entry {
	if dir == "." {
		return entries
	}
	var out []wsync.Entry
	for _, e := range entries {
		if rest, ok := strings.CutPrefix(e.Path, dir+"/"); ok {
			e.Path = rest
			out = append(out, e)
		}
	}
	return out
}

func dirsUnder(dirs []string, dir string) []string {
	if dir == "." {
		return dirs
	}
	var out []string
	for _, p := range dirs {
		if rest, ok := strings.CutPrefix(p, dir+"/"); ok {
			out = append(out, rest)
		}
	}
	return out
}

// MarkFork records a running session's workspace just before it is forked.
// A file written between the two is at worst reported as a conflict later.
func MarkFork(ctx context.Context, client *api.Client, id, token string, maxEntries int) error {
	all := End{SandboxID: id, Token: token, Dir: "."}
	t, _, err := readSource(ctx, client, all, maxEntries)
	if err != nil {
		return err
	}
	points := append([]wsync.Record{newRecord(id, t.files, emptyDirs(t.dirs))}, readRecords(ctx, client, all, wsync.ForkRecordDir, maxEntries)...)
	return writeRecords(ctx, client, all, wsync.ForkRecordDir, points[:min(len(points), wsync.MaxForkPoints)])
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

// readRecords answers a sandbox's records in dir; none when they are
// missing, damaged or larger than records of maxEntries files get.
func readRecords(ctx context.Context, client *api.Client, end End, dir string, maxEntries int) []wsync.Record {
	end.Dir = dir
	most := int64(wsync.MaxForkPoints) * int64(maxEntries) * entryBytes
	files, err := readFiles(ctx, client, end, []string{wsync.RecordFile}, most)
	if err != nil || files[wsync.RecordFile] == nil {
		return nil
	}
	return wsync.DecodeRecords(files[wsync.RecordFile], most)
}

func writeRecords(ctx context.Context, client *api.Client, end End, dir string, records []wsync.Record) error {
	data, err := wsync.EncodeRecords(records)
	if err != nil {
		return err
	}
	return writeRecordFile(ctx, client, end, dir, wsync.RecordFile, data)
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

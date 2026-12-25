package sandboxtransfer

// What two sandboxes last had in common. It is read from two kinds of
// records, which the sandboxes keep themselves so that any client finds them:
//
//   - A pair record, written to both sandboxes after each transfer, holds
//     what the two then agreed on.
//   - A fork point, written just before a session is forked (MarkFork), holds
//     its workspace at that moment. Every fork takes it along, so a fork and
//     its source, or two forks, find the state they started from.
//
// Records live in directories named as a sync's staging directory, which
// every release of the guest leaves out of syncs, archives and diffs. A fork
// or a checkpoint carries them, and they stay true there: a state that a
// sandbox had is also one its forks had. Of several, the newest is used.
//
// A record is its sandbox's word, but it can claim that a file was agreed on
// only by the hash of its contents.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	recordFile = "record.json.gz"
	// maxForkPoints is how many a sandbox keeps: enough for forks of forks.
	maxForkPoints = 4
)

// record is a state of a directory.
type record struct {
	ID string `json:"id"`
	// SandboxID is the peer a pair record is with, or the session a fork
	// point was taken of.
	SandboxID string        `json:"sandbox_id"`
	At        int64         `json:"at_ms"`
	Entries   []wsync.Entry `json:"entries"`
}

type recordList struct {
	Version int      `json:"version"`
	Records []record `json:"records"`
}

func recordDir(name string) string {
	return wsync.StagingPrefix + uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:transfer:"+name)).String()
}

func pairDir(own, peer End) string {
	return recordDir("pair\n" + peer.SandboxID + "\n" + peer.Dir + "\n" + own.Dir)
}

var forkDir = recordDir("fork")

// ancestor answers the newest state both directories came from.
func ancestor(ctx context.Context, client *api.Client, o Options) (wsync.Index, bool) {
	var newest record
	take := func(r record) {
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
		points := [2][]record{readRecords(ctx, client, o.To, forkDir, o.MaxEntries), readRecords(ctx, client, o.From, forkDir, o.MaxEntries)}
		for i, side := range sides {
			for _, r := range points[i] {
				if r.SandboxID == side[1].SandboxID || slices.ContainsFunc(points[1-i], func(q record) bool { return q.ID == r.ID }) {
					r.Entries = under(r.Entries, side[0].Dir)
					take(r)
				}
			}
		}
	}
	return wsync.NewIndex(newest.Entries), newest.ID != ""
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

// MarkFork records a running session's workspace just before it is forked.
// A file written between the two is at worst reported as a conflict later.
func MarkFork(ctx context.Context, client *api.Client, id, token string, maxEntries int) error {
	all := End{SandboxID: id, Token: token, Dir: "."}
	idx, _, err := readSource(ctx, client, all, maxEntries)
	if err != nil {
		return err
	}
	points := append([]record{newRecord(id, idx)}, readRecords(ctx, client, all, forkDir, maxEntries)...)
	return writeRecords(ctx, client, all, forkDir, points[:min(len(points), maxForkPoints)])
}

func newRecord(sandboxID string, idx wsync.Index) record {
	r := record{ID: uuid.NewString(), SandboxID: sandboxID, At: time.Now().UnixMilli(), Entries: make([]wsync.Entry, 0, len(idx))}
	for _, e := range idx {
		r.Entries = append(r.Entries, e)
	}
	slices.SortFunc(r.Entries, func(a, b wsync.Entry) int { return strings.Compare(a.Path, b.Path) })
	return r
}

// keepPair records in both sandboxes what they now agree on.
func keepPair(ctx context.Context, client *api.Client, o Options, agreed wsync.Index) error {
	r := newRecord("", agreed)
	var errs []error
	for _, side := range [][2]End{{o.To, o.From}, {o.From, o.To}} {
		own, peer := side[0], side[1]
		r.SandboxID = peer.SandboxID
		errs = append(errs, writeRecords(ctx, client, own, pairDir(own, peer), []record{r}))
	}
	return errors.Join(errs...)
}

// readRecords answers a sandbox's records in dir; none when they are
// missing, damaged or larger than records of maxEntries files get.
func readRecords(ctx context.Context, client *api.Client, end End, dir string, maxEntries int) []record {
	end.Dir = dir
	most := int64(maxForkPoints) * int64(maxEntries) * entryBytes
	files, err := readFiles(ctx, client, end, []string{recordFile}, most)
	if err != nil || files[recordFile] == nil {
		return nil
	}
	gz, err := gzip.NewReader(bytes.NewReader(files[recordFile]))
	if err != nil {
		return nil
	}
	var list recordList
	if err := json.NewDecoder(io.LimitReader(gz, most)).Decode(&list); err != nil || list.Version != 1 {
		return nil
	}
	list.Records = slices.DeleteFunc(list.Records, func(r record) bool { return r.ID == "" })
	for i := range list.Records {
		r := &list.Records[i]
		r.Entries = slices.DeleteFunc(r.Entries, func(e wsync.Entry) bool { return !wsync.SyncableRemoteEntry(e, nil) })
	}
	return list.Records
}

func writeRecords(ctx context.Context, client *api.Client, end End, dir string, records []record) error {
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	if err := errors.Join(json.NewEncoder(gz).Encode(recordList{Version: 1, Records: records}), gz.Close()); err != nil {
		return err
	}
	_, err := client.WriteSandboxFile(ctx, end.SandboxID, end.Token, path.Join("/workspace", dir, recordFile), data.Bytes(), true)
	return err
}

package wsync

import (
	"bytes"
	"compress/gzip"
	"crypto/sha1" //nolint:gosec // UUID version 5 is defined on SHA-1; it names a directory
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"time"
)

// Records are what sandboxes remember of a state they had in common with
// another one, for bringing files from one to the other (ADR-20261218140941
// amendments 16 and 17). They live in directories of the workspace named as
// a sync's staging directory, which every release of the guest leaves out of
// syncs, archives and diffs, and which a fork takes along.
const (
	RecordFile = "record.json.gz"
	// TextsFile holds the contents of the records' small text files, by
	// hash, so that edits both sides made since can be merged.
	TextsFile = "texts.json.gz"
	// MaxForkPoints is how many fork points a sandbox keeps: enough for
	// forks of forks.
	MaxForkPoints = 4
	// RecordTextsMaxBytes bounds the contents in one TextsFile.
	RecordTextsMaxBytes = 8 << 20

	recordVersion = 1
)

// Record is a state of a directory.
type Record struct {
	ID string `json:"id"`
	// SandboxID is the peer a pair record is with, or the session a fork
	// point was taken of.
	SandboxID string  `json:"sandbox_id"`
	At        int64   `json:"at_ms"`
	Entries   []Entry `json:"entries"`
	// Dirs are the empty directories.
	Dirs []string `json:"dirs,omitempty"`
}

type recordList struct {
	Version int      `json:"version"`
	Records []Record `json:"records"`
}

type recordTexts struct {
	Version int               `json:"version"`
	Texts   map[string]string `json:"texts"`
}

// ForkRecordDir holds the fork points of a workspace.
var ForkRecordDir = recordDir("fork")

// PairRecordDir holds what a sandbox's directory ownDir last had in common
// with peerDir of another sandbox.
func PairRecordDir(ownDir, peer, peerDir string) string {
	return recordDir("pair\n" + peer + "\n" + peerDir + "\n" + ownDir)
}

// recordDir is StagingPrefix and a UUID version 5 in the URL name space.
func recordDir(name string) string {
	space, _ := hex.DecodeString("6ba7b8119dad11d180b400c04fd430c8")
	sum := sha1.Sum(append(space, "gregale:transfer:"+name...)) //nolint:gosec // see the import
	id := sum[:16]
	id[6], id[8] = id[6]&0x0f|0x50, id[8]&0x3f|0x80
	h := hex.EncodeToString(id)
	return StagingPrefix + h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// EncodeRecords is the contents of a RecordFile.
func EncodeRecords(records []Record) ([]byte, error) {
	return encodeRecordFile(recordList{Version: recordVersion, Records: records})
}

// DecodeRecords reads a RecordFile, at most most bytes of it. A sandbox is
// not trusted to have written it well: a damaged one holds no records.
func DecodeRecords(data []byte, most int64) []Record {
	var list recordList
	if !decodeRecordFile(data, most, &list) || list.Version != recordVersion {
		return nil
	}
	var out []Record
	for _, r := range list.Records {
		if r.ID == "" {
			continue
		}
		entries := make([]Entry, 0, len(r.Entries))
		for _, e := range r.Entries {
			if SyncableRemoteEntry(e, nil) {
				entries = append(entries, e)
			}
		}
		r.Entries = entries
		r.Dirs = slices.DeleteFunc(r.Dirs, func(p string) bool { return !SyncableRemoteDir(p, nil) })
		out = append(out, r)
	}
	return out
}

// EncodeTexts is the contents of a TextsFile.
func EncodeTexts(texts map[string][]byte) ([]byte, error) {
	out := recordTexts{Version: recordVersion, Texts: make(map[string]string, len(texts))}
	for hash, data := range texts {
		out.Texts[hash] = string(data)
	}
	return encodeRecordFile(out)
}

// DecodeTexts reads a TextsFile, keeping the texts that are what their hash
// says.
func DecodeTexts(data []byte) map[string][]byte {
	var in recordTexts
	// Escapes can make JSON of a text longer than it is, rarely twice.
	if !decodeRecordFile(data, 2*RecordTextsMaxBytes+1<<20, &in) || in.Version != recordVersion {
		return nil
	}
	out := make(map[string][]byte, len(in.Texts))
	for hash, text := range in.Texts {
		if hashBytes([]byte(text)) == hash {
			out[hash] = []byte(text)
		}
	}
	return out
}

func encodeRecordFile(v any) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	err := errors.Join(json.NewEncoder(gz).Encode(v), gz.Close())
	return buf.Bytes(), err
}

func decodeRecordFile(data []byte, most int64, v any) bool {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return false
	}
	return json.NewDecoder(io.LimitReader(gz, most)).Decode(v) == nil
}

// Texts collects contents for a TextsFile, up to RecordTextsMaxBytes.
type Texts struct {
	m     map[string][]byte
	bytes int
}

// Add keeps data when it is small text and there is room for it.
func (t *Texts) Add(hash string, data []byte) {
	if _, ok := t.m[hash]; ok || t.bytes+len(data) > RecordTextsMaxBytes || len(data) > MergeMaxBytes || !IsText(data) {
		return
	}
	if t.m == nil {
		t.m = map[string][]byte{}
	}
	t.m[hash] = data
	t.bytes += len(data)
}

// Map answers the contents by hash.
func (t *Texts) Map() map[string][]byte { return t.m }

// UntouchedSince splits a scan's entries into those that are still as they
// were at since, and the paths of those that may not be. A write, a rename
// and a change of mode all move a file's change time, which a user cannot
// set back; a directory renamed since says so for everything in it. Nothing
// is known where the system has no change times.
func UntouchedSince(root *os.Root, entries []Entry, since time.Time) (same []Entry, touched []string) {
	c := changeTimes{root: root, bound: since.UnixNano(), dirs: map[string]bool{".": true}}
	for _, e := range entries {
		if c.dirUntouched(path.Dir(e.Path)) && c.untouched(e.Path) {
			same = append(same, e)
		} else {
			touched = append(touched, e.Path)
		}
	}
	return same, touched
}

// DirsUntouchedSince are the empty ones of a scan's directories that were
// empty at since too.
func DirsUntouchedSince(root *os.Root, dirs Dirs, since time.Time) []string {
	c := changeTimes{root: root, bound: since.UnixNano(), dirs: map[string]bool{".": true}}
	var out []string
	for _, p := range dirs.List() {
		if !dirs[p] && c.dirUntouched(p) {
			out = append(out, p)
		}
	}
	return out
}

// changeTimes compares change times with bound, in Unix nanoseconds.
type changeTimes struct {
	root  *os.Root
	bound int64
	dirs  map[string]bool
}

func (c changeTimes) untouched(name string) bool {
	info, err := c.root.Lstat(name)
	if err != nil {
		return false
	}
	key := statKey(name, info)
	return key.CtimeNs != 0 && key.CtimeNs <= c.bound
}

func (c changeTimes) dirUntouched(name string) bool {
	ok, seen := c.dirs[name]
	if !seen {
		ok = c.dirUntouched(path.Dir(name)) && c.untouched(name)
		c.dirs[name] = ok
	}
	return ok
}

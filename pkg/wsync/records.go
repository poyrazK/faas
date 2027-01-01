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
	"strings"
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
	// Unknown are files whose state then is not known, and UnknownDirs the
	// directories that may have held more than is listed: a fork's programs
	// ran before its guest looked.
	Unknown     []string `json:"unknown,omitempty"`
	UnknownDirs []string `json:"unknown_dirs,omitempty"`
}

type recordList struct {
	Version int      `json:"version"`
	Records []Record `json:"records"`
}

// RecordLimits bound what DecodeRecords takes from a file.
type RecordLimits struct {
	// Entries bounds each list of one record, and Bytes the JSON of all.
	Entries int
	Bytes   int64
}

// recordValueBytes bounds one JSON value in a RecordFile: an entry's path is
// far shorter.
const recordValueBytes = 1 << 20

type recordTexts struct {
	Version int               `json:"version"`
	Texts   map[string]string `json:"texts"`
}

// RecordIgnoreFile keeps a record directory out of a git repository that
// /workspace may be; RecordIgnore is its contents.
const (
	RecordIgnoreFile = ".gitignore"
	RecordIgnore     = "*\n"
)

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

// DecodeRecords reads a RecordFile. A sandbox is not trusted to have written
// it well: a damaged one, or one over the limits, holds no records. keep,
// when set, picks the records to take by their ID, SandboxID and At; the
// others are answered without their files.
func DecodeRecords(data []byte, limits RecordLimits, keep func(Record) bool) []Record {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	d := &recordDecoder{limits: limits, keep: keep}
	in := &valueLimit{r: io.LimitReader(gz, limits.Bytes)}
	d.dec = json.NewDecoder(in)
	in.dec = d.dec
	version := 0
	err = d.object(func(key string) error {
		switch key {
		case "version":
			return d.dec.Decode(&version)
		case "records":
			return d.array(d.record)
		}
		return d.skip()
	})
	if err != nil || version != recordVersion {
		return nil
	}
	return d.records
}

// valueLimit fails a decoder that buffers a value over recordValueBytes.
type valueLimit struct {
	r   io.Reader
	n   int64
	dec *json.Decoder
}

func (v *valueLimit) Read(p []byte) (int, error) {
	if v.n-v.dec.InputOffset() > recordValueBytes {
		return 0, errDamagedRecord
	}
	n, err := v.r.Read(p)
	v.n += int64(n)
	return n, err
}

var errDamagedRecord = errors.New("wsync: a damaged record")

// recordDecoder reads a RecordFile one entry at a time, so that it holds no
// more than what is kept.
type recordDecoder struct {
	dec     *json.Decoder
	limits  RecordLimits
	keep    func(Record) bool
	records []Record
}

func (d *recordDecoder) delim(want json.Delim) error {
	t, err := d.dec.Token()
	if err == nil && t != want {
		err = errDamagedRecord
	}
	return err
}

func (d *recordDecoder) object(field func(key string) error) error {
	if err := d.delim('{'); err != nil {
		return err
	}
	for d.dec.More() {
		t, err := d.dec.Token()
		if err != nil {
			return err
		}
		key, _ := t.(string)
		if err := field(key); err != nil {
			return err
		}
	}
	return d.delim('}')
}

func (d *recordDecoder) array(item func() error) error {
	t, err := d.dec.Token()
	if err != nil || t == nil { // null is an empty list
		return err
	}
	if t != json.Delim('[') {
		return errDamagedRecord
	}
	for d.dec.More() {
		if err := item(); err != nil {
			return err
		}
	}
	return d.delim(']')
}

// skip passes over a value without holding it.
func (d *recordDecoder) skip() error {
	for depth := 0; ; {
		t, err := d.dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

func (d *recordDecoder) record() error {
	if len(d.records) >= MaxForkPoints {
		return errDamagedRecord
	}
	var r Record
	picked := 0 // 0 not asked, 1 yes, 2 no
	list := func(item func() error) error {
		if picked == 0 { // the names come first
			if picked = 1; d.keep != nil && !d.keep(r) {
				picked = 2
			}
		}
		if picked == 2 {
			return d.skip()
		}
		left := d.limits.Entries
		return d.array(func() error {
			if left--; left < 0 {
				return errDamagedRecord
			}
			return item()
		})
	}
	paths := func(to *[]string, valid func(string) bool) error {
		return list(func() error {
			var p string
			if err := d.dec.Decode(&p); err != nil {
				return err
			}
			if valid(p) {
				*to = append(*to, p)
			}
			return nil
		})
	}
	err := d.object(func(key string) error {
		switch key {
		case "id":
			return d.dec.Decode(&r.ID)
		case "sandbox_id":
			return d.dec.Decode(&r.SandboxID)
		case "at_ms":
			return d.dec.Decode(&r.At)
		case "entries":
			return list(func() error {
				var e Entry
				if err := d.dec.Decode(&e); err != nil {
					return err
				}
				if SyncableRemoteEntry(e, nil) {
					r.Entries = append(r.Entries, e)
				}
				return nil
			})
		case "unknown":
			return paths(&r.Unknown, ValidPath)
		case "dirs":
			return paths(&r.Dirs, func(p string) bool { return SyncableRemoteDir(p, nil) })
		case "unknown_dirs":
			return paths(&r.UnknownDirs, func(p string) bool { return p == "." || ValidPath(p) })
		}
		return d.skip()
	})
	if err == nil && r.ID != "" {
		d.records = append(d.records, r)
	}
	return err
}

// KeepForkPoints is points, the newest first, cut to what a sandbox keeps:
// three of one session (a fork's own and two marks), so that marks made at
// every fork do not push out where the session itself came from.
func KeepForkPoints(points []Record) []Record {
	var out []Record
	of := map[string]int{}
	for _, r := range points {
		if of[r.SandboxID]++; of[r.SandboxID] < MaxForkPoints && len(out) < MaxForkPoints {
			out = append(out, r)
		}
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
	// Texts bounds them as they are escaped.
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
	enc := json.NewEncoder(gz)
	enc.SetEscapeHTML(false) // six bytes for each < of an HTML file
	err := errors.Join(enc.Encode(v), gz.Close())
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
	if _, ok := t.m[hash]; ok || len(data) > MergeMaxBytes || !IsText(data) {
		return
	}
	size := escapedBytes(data)
	if t.bytes+size > RecordTextsMaxBytes {
		return
	}
	if t.m == nil {
		t.m = map[string][]byte{}
	}
	t.m[hash] = data
	t.bytes += size
}

// escapedBytes is at least what a text takes in JSON.
func escapedBytes(data []byte) int {
	n := len(data)
	for _, b := range data {
		switch {
		case b == '"' || b == '\\' || b == '\n' || b == '\t' || b == '\r':
			n++
		case b < 0x20:
			n += 5
		case b == 0xe2: // U+2028 and U+2029 are escaped
			n += 3
		}
	}
	return n
}

// secretNames are files that commonly hold credentials.
var secretNames = []string{".env", ".env.*", "*.env", ".envrc", ".npmrc", ".yarnrc.yml", ".pypirc", ".netrc", "_netrc", ".pgpass", ".my.cnf", ".htpasswd",
	".git-credentials", ".dockerconfigjson", "credentials", "credentials.*", "*credentials.json", "secret", "secret.*", "secrets", "secrets.*",
	"service-account*.json", "service_account*.json", "*.pem", "*.key", "*.p8", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.ppk", "*.tfvars", "*.tfvars.json", "*.tfstate",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "kubeconfig"}

// SecretFile reports whether the file at p commonly holds credentials. Its
// contents are kept in no record, where they would outlive it.
func SecretFile(p string) bool {
	name := strings.ToLower(path.Base(p))
	return slices.ContainsFunc(secretNames, func(pattern string) bool {
		ok, _ := path.Match(pattern, name)
		return ok
	})
}

// Map answers the contents by hash.
func (t *Texts) Map() map[string][]byte { return t.m }

// UntouchedSince splits a scan's entries into those that are still as they
// were at since, and the paths of those that may not be. A write, a rename
// and a change of mode all move a file's change time, which a user cannot
// set back. A directory renamed since says so for everything in it; one that
// only gained or lost an entry does not (DirChanged). Nothing is known where
// the system has no change times.
func UntouchedSince(root *os.Root, entries []Entry, since time.Time) (same []Entry, touched []string) {
	bound := since.UnixNano()
	dirs := map[string]bool{".": true}
	var inPlace func(name string) bool
	inPlace = func(name string) bool {
		ok, seen := dirs[name]
		if !seen {
			_, moved := DirChanged(root, name, since)
			ok = !moved && inPlace(path.Dir(name))
			dirs[name] = ok
		}
		return ok
	}
	for _, e := range entries {
		info, err := root.Lstat(e.Path)
		if err == nil && inPlace(path.Dir(e.Path)) {
			if key := statKey(e.Path, info); key.CtimeNs != 0 && key.CtimeNs <= bound {
				same = append(same, e)
				continue
			}
		}
		touched = append(touched, e.Path)
	}
	return same, touched
}

// DirChanged reports whether a directory may have gained or lost an entry
// since, and whether it may have been renamed. Adding and removing entries
// set its modification and change times to one time; a rename and a change of
// mode move the change time alone.
func DirChanged(root *os.Root, name string, since time.Time) (changed, moved bool) {
	info, err := root.Lstat(name)
	if err != nil {
		return true, true
	}
	key := statKey(name, info)
	changed = key.CtimeNs == 0 || key.CtimeNs > since.UnixNano()
	return changed, changed && (key.CtimeNs == 0 || key.CtimeNs != key.MtimeNs)
}

package wsync

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MergeMaxBytes bounds a file whose edits are merged. Files from
	// ChunkThreshold up travel as chunks and are rarely hand-edited.
	MergeMaxBytes = ChunkThreshold - 1
	// basesMaxBytes bounds the contents kept for one directory pair; files
	// past it are not merged.
	basesMaxBytes = 256 << 20
	// basesKeep is how long a pair's contents outlast its last sync.
	basesKeep = 14 * 24 * time.Hour
	basesExt  = ".bases"
	// basesPackMin is how many new files go into one pack rather than a file
	// each: a first sync of 20,000 files would spend 13 s creating as many.
	basesPackMin = 64

	basesPackExt  = ".pack"
	basesIndexExt = ".index"
)

// Bases holds the contents of the text files two sides last agreed on, for
// merging edits both made since (ADR-20261218140941 amendment 5): beside the
// pair's base file, a file per SHA-256, or many in a pack. The zero Bases
// keeps nothing.
type Bases struct {
	dir string
	// packed is where the packs hold each content; nil until read.
	packed map[string]packedBase
	// from is another pair's store, read for what this one does not hold.
	from *Bases
}

type packedBase struct {
	pack string
	off  int64
	size int64
}

// basesIndex lists a pack's contents: offset and size by SHA-256. It is
// written after its pack, so a pack without one was cut short.
type basesIndex struct {
	Version int                 `json:"version"`
	Size    int64               `json:"size"`
	Files   map[string][2]int64 `json:"files"`
}

// OpenBases is the store beside the base file at statePath.
func OpenBases(statePath string) *Bases {
	if statePath == "" {
		return &Bases{}
	}
	return &Bases{dir: strings.TrimSuffix(statePath, ".json") + basesExt}
}

// Inherit makes Get answer from the store beside the base file at statePath
// too, for a session started from the one that store belongs to.
func (b *Bases) Inherit(statePath string) { b.from = OpenBases(statePath) }

// RecordName names the base file at statePath, for another record to say that
// its entries need the contents beside it; "" for none.
func RecordName(statePath string) string {
	if statePath == "" {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(statePath), ".json")
}

// InheritRecord is Inherit for the record of that name beside statePath. It
// does nothing for "" or anything but a name.
func (b *Bases) InheritRecord(statePath, name string) {
	if statePath != "" && name != "" && name == filepath.Base(name) && filepath.IsLocal(name) {
		b.Inherit(filepath.Join(filepath.Dir(statePath), name+".json"))
	}
}

// Get answers the text whose SHA-256 is hash.
func (b *Bases) Get(hash string) ([]byte, bool) {
	if data, ok := b.get(hash); ok || b.from == nil {
		return data, ok
	}
	return b.from.Get(hash)
}

func (b *Bases) get(hash string) ([]byte, bool) {
	if b.dir == "" || !ValidHash(hash) {
		return nil, false
	}
	//nolint:forbidigo // the client's own state file under the user cache directory
	if data, err := os.ReadFile(filepath.Join(b.dir, hash)); err == nil && hashBytes(data) == hash {
		return data, true
	}
	b.load()
	return b.unpack(hash)
}

func (b *Bases) unpack(hash string) ([]byte, bool) {
	at, ok := b.packed[hash]
	if !ok {
		return nil, false
	}
	f, err := os.Open(filepath.Join(b.dir, at.pack+basesPackExt)) //nolint:forbidigo,gosec // as in Get
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, at.size)
	if _, err := f.ReadAt(data, at.off); err != nil || hashBytes(data) != hash {
		return nil, false
	}
	return data, true
}

// load reads the packs' indexes.
func (b *Bases) load() {
	if b.packed != nil {
		return
	}
	b.packed = map[string]packedBase{}
	entries, _ := os.ReadDir(b.dir)
	for _, e := range entries {
		pack, ok := strings.CutSuffix(e.Name(), basesIndexExt)
		if !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(b.dir, e.Name())) //nolint:forbidigo // as in Get
		var idx basesIndex
		if err != nil || json.Unmarshal(data, &idx) != nil || idx.Version != 1 {
			continue
		}
		if info, err := os.Stat(filepath.Join(b.dir, pack+basesPackExt)); err != nil || info.Size() != idx.Size {
			continue
		}
		for hash, at := range idx.Files {
			if at[0] >= 0 && at[1] >= 0 && at[1] <= MergeMaxBytes && at[0]+at[1] <= idx.Size {
				b.packed[hash] = packedBase{pack: pack, off: at[0], size: at[1]}
			}
		}
	}
}

// Put keeps data under its hash.
func (b *Bases) Put(hash string, data []byte) error {
	if b.dir == "" {
		return nil
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	return b.writeFile(hash, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func (b *Bases) writeFile(name string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(b.dir, ".base-*")
	if err != nil {
		return err
	}
	if err := errors.Join(write(tmp), tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(b.dir, name))
}

// Keep makes the store hold the text files of base, read from the local
// tree, and nothing else. It is best effort: a file missing from it is a
// conflict when both sides edit it.
func (b *Bases) Keep(root *os.Root, base Index) {
	if b.dir == "" || os.MkdirAll(b.dir, 0o700) != nil {
		return
	}
	b.packed = nil
	b.load()
	have := map[string]bool{}
	entries, _ := os.ReadDir(b.dir)
	for _, e := range entries {
		have[e.Name()] = true
	}
	want := map[string]bool{}
	var missing []Entry
	var total int64
	for _, p := range slices.Sorted(maps.Keys(base)) {
		e := base[p]
		if !Mergeable(&e) || want[e.Hash] {
			continue
		}
		if total += e.Size; total > basesMaxBytes {
			break
		}
		want[e.Hash] = true
		if _, packed := b.packed[e.Hash]; !packed && !have[e.Hash] {
			missing = append(missing, e)
		}
	}
	keep := b.livePacks(want)
	// What a pack mostly gone still holds moves to the next one.
	var moved []string
	for hash, at := range b.packed {
		if want[hash] && !keep[at.pack] && !have[hash] {
			moved = append(moved, hash)
		}
	}
	slices.Sort(moved)
	if !b.add(root, missing, moved, keep) {
		return
	}
	for name := range have {
		pack := strings.TrimSuffix(strings.TrimSuffix(name, basesPackExt), basesIndexExt)
		if !want[name] && !keep[pack] {
			_ = os.Remove(filepath.Join(b.dir, name))
		}
	}
	b.packed = nil
	now := time.Now()
	_ = os.Chtimes(b.dir, now, now)
	pruneBases(filepath.Dir(b.dir), now)
}

// livePacks are the packs at least half of whose bytes are still wanted.
func (b *Bases) livePacks(want map[string]bool) map[string]bool {
	all, live := map[string]int64{}, map[string]int64{}
	for hash, at := range b.packed {
		all[at.pack] += at.size
		if want[hash] {
			live[at.pack] += at.size
		}
	}
	keep := map[string]bool{}
	for pack, size := range all {
		if live[pack]*2 >= size && live[pack] > 0 {
			keep[pack] = true
		}
	}
	return keep
}

// add stores the missing files and the moved contents: a few as a file each,
// many as one pack, which it adds to keep.
func (b *Bases) add(root *os.Root, missing []Entry, moved []string, keep map[string]bool) bool {
	each := func(store func(hash string, data []byte) error) error {
		for _, e := range missing {
			data, ok := ReadEntry(root, e)
			if !ok {
				continue // edited since: the next sync has a new version of it
			}
			if !IsText(data) {
				// Recorded empty, so the next sync does not read it again; Get
				// answers nothing for it.
				data = nil
			}
			if err := store(e.Hash, data); err != nil {
				return err
			}
		}
		for _, hash := range moved {
			if data, ok := b.unpack(hash); ok {
				if err := store(hash, data); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if len(missing)+len(moved) < basesPackMin {
		return each(b.Put) == nil
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	pack := hex.EncodeToString(id[:])
	idx := basesIndex{Version: 1, Files: map[string][2]int64{}}
	err := b.writeFile(pack+basesPackExt, func(w io.Writer) error {
		buf := bufio.NewWriterSize(w, 1<<20)
		err := each(func(hash string, data []byte) error {
			idx.Files[hash] = [2]int64{idx.Size, int64(len(data))}
			idx.Size += int64(len(data))
			_, err := buf.Write(data)
			return err
		})
		return errors.Join(err, buf.Flush())
	})
	if err != nil {
		return false
	}
	keep[pack] = true
	return b.writeFile(pack+basesIndexExt, func(w io.Writer) error { return json.NewEncoder(w).Encode(idx) }) == nil
}

// pruneBases removes the contents of pairs not synced lately.
func pruneBases(state string, now time.Time) {
	entries, _ := os.ReadDir(state)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() && strings.HasSuffix(e.Name(), basesExt) && now.Sub(info.ModTime()) > basesKeep {
			_ = os.RemoveAll(filepath.Join(state, e.Name()))
		}
	}
}

// Mergeable reports whether edits of e may be merged by lines, as far as its
// type and size tell.
func Mergeable(e *Entry) bool {
	return e != nil && e.Type == TypeFile && e.Size <= MergeMaxBytes
}

// ReadEntry reads a Mergeable file under root, if it is still what e says.
func ReadEntry(root *os.Root, e Entry) ([]byte, bool) {
	f, err := root.Open(e.Path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MergeMaxBytes+1))
	return data, err == nil && hashBytes(data) == e.Hash
}

// IsText reports whether data is UTF-8 text.
func IsText(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

// MergedEntry is the entry of merged, the text two edits of base were merged
// to. The executable bit is merged too: the side that changed it wins.
func MergedEntry(base, local, remote Entry, merged []byte) Entry {
	e := local
	if exec := func(e Entry) bool { return e.Mode&0o111 != 0 }; exec(local) == exec(base) {
		e.Mode = remote.Mode
	}
	e.Size, e.Hash = int64(len(merged)), hashBytes(merged)
	return e
}

// BrokeJSON reports a merge that left a .json file no longer JSON although
// every version it came from was: two edits a line merge joins into an
// extra or missing comma.
func BrokeJSON(p string, merged []byte, from ...[]byte) bool {
	if !strings.EqualFold(filepath.Ext(p), ".json") || json.Valid(merged) {
		return false
	}
	for _, text := range from {
		if !json.Valid(text) {
			return false
		}
	}
	return true
}

// HashText is the hash an entry of a file with these contents has.
func HashText(data []byte) string { return hashBytes(data) }

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

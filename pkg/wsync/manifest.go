package wsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Entry types. Directories are not entries: a sync carries files and links,
// and creates the directories they need. Empty ones are listed apart (dirs.go).
const (
	TypeFile    = "file"
	TypeSymlink = "symlink"
)

// Absent is the version of a path that does not exist.
const Absent = "-"

// Entry is one file or link of a tree.
type Entry struct {
	// Path is slash-separated, relative to the sync root.
	Path string `json:"path"`
	Type string `json:"type"`
	// Mode is a file's permission bits; only the executable bits are synced.
	Mode uint32 `json:"mode,omitempty"`
	Size int64  `json:"size,omitempty"`
	// Hash is the SHA-256 of a file's contents, or of a link's target.
	Hash string `json:"hash"`
}

// Version identifies what a sync compares: the type, the contents and
// whether the file is executable. Two entries with one version are in sync.
func (e *Entry) Version() string {
	if e == nil {
		return Absent
	}
	v := e.Type[:1] + ":" + e.Hash
	if e.Type == TypeFile && e.Mode&0o111 != 0 {
		v += ":x"
	}
	return v
}

// ValidVersion reports whether v is Absent or a version Entry.Version makes.
func ValidVersion(v string) bool {
	if v == Absent {
		return true
	}
	kind, rest, ok := strings.Cut(v, ":")
	if !ok || (kind != "f" && kind != "s") {
		return false
	}
	hash, exec, hasExec := strings.Cut(rest, ":")
	if hasExec && (exec != "x" || kind != "f") {
		return false
	}
	return ValidHash(hash)
}

// ValidHash reports whether h is a lowercase hex SHA-256.
func ValidHash(h string) bool {
	if len(h) != sha256.Size*2 {
		return false
	}
	for _, c := range h {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ValidPath reports whether p is a clean, slash-separated, relative path
// that stays inside the sync root. Line breaks are refused: a fetch names
// its paths one per line, so a name holding one could never be fetched.
// So is a name that is not UTF-8, or holds U+FFFD: a manifest is JSON,
// which writes every invalid byte as U+FFFD, so the two sides would name
// different paths.
func ValidPath(p string) bool {
	return p != "" && p != "." && fs.ValidPath(p) && !strings.ContainsAny(p, "\\\x00\n\r") && !strings.ContainsRune(p, utf8.RuneError)
}

// SyncableRemoteEntry reports whether an entry the other side's manifest
// lists may be planned on: a valid path the matcher keeps (never .git or a
// staging name), naming a file or link with a valid hash. A side that does
// not trust the other drops the rest, so a pull cannot write a path its own
// scan would never list, such as .git/hooks.
func SyncableRemoteEntry(e Entry, m *Matcher) bool {
	if !ValidPath(e.Path) || !ValidHash(e.Hash) || (e.Type != TypeFile && e.Type != TypeSymlink) {
		return false
	}
	if m == nil {
		m = &Matcher{}
	}
	return !m.Ignored(e.Path, false)
}

// syncableName reports whether a scan may list a directory entry's name:
// one ValidPath would refuse (a line break, a name that is not UTF-8) is
// skipped on both sides. ContainsRune finds an invalid byte as U+FFFD.
func syncableName(name string) bool {
	return !strings.ContainsAny(name, "\n\r") && !strings.ContainsRune(name, utf8.RuneError)
}

// HashLink is a link entry's hash.
func HashLink(target string) string {
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:])
}

// Cache remembers hashes of files whose stat has not changed, so a rescan
// reads only what changed. Implementations must be safe for concurrent use.
type Cache interface {
	Get(key StatKey) (string, bool)
	Put(key StatKey, hash string)
}

// StatKey is what a cached hash is valid for: the path and the stat fields
// any write changes.
type StatKey struct {
	Path    string
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNs int64
	CtimeNs int64
}

// MemoryCache is a bounded in-memory Cache.
type MemoryCache struct {
	mu  sync.Mutex
	m   map[string]memoryCacheEntry
	max int
}

type memoryCacheEntry struct {
	key  StatKey
	hash string
}

// NewMemoryCache holds at most max hashes; past it, it starts over.
func NewMemoryCache(max int) *MemoryCache {
	return &MemoryCache{m: map[string]memoryCacheEntry{}, max: max}
}

func (c *MemoryCache) Get(key StatKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key.Path]
	if !ok || e.key != key {
		return "", false
	}
	return e.hash, true
}

func (c *MemoryCache) Put(key StatKey, hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		if _, ok := c.m[key.Path]; !ok {
			clear(c.m)
		}
	}
	c.m[key.Path] = memoryCacheEntry{key: key, hash: hash}
}

// ScanLimits bound one scan.
type ScanLimits struct {
	MaxEntries int
	// MaxBytes bounds the files' total size; 0 means no bound.
	MaxBytes int64
}

// ErrScanLimit is a scan that found more than its limits allow.
var ErrScanLimit = errors.New("wsync: the tree is over the sync limits")

// ScanResult is a tree's manifest, sorted by path.
type ScanResult struct {
	Entries []Entry
	Bytes   int64
	// IgnoreFiles are the nested ignore files found, root-relative, when the
	// scan read them.
	IgnoreFiles []string
	// Matcher is the options' matcher with the ignore files found added
	// when the scan read them (the options' own matcher is left unchanged);
	// otherwise the options' matcher.
	Matcher *Matcher
	// Rules is Matcher without the paths that were left out only because they
	// could not be read, which may change.
	Rules *Matcher
	// Dirs are the directories that hold nothing synced, when the options
	// asked for them.
	Dirs Dirs
	// Skipped are the paths the rules keep but a sync cannot carry.
	Skipped []Skipped
}

// Skipped is a path a sync leaves out, and why.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Why a path is Skipped.
const (
	SkippedName       = "its name holds a line break or is not UTF-8"
	SkippedUnreadable = "it cannot be read"
)

// ScanOptions configure Scan.
type ScanOptions struct {
	Matcher *Matcher
	Cache   Cache
	Limits  ScanLimits
	// ReadIgnoreFiles adds every ignore file found in a directory below the
	// root to the matcher as the walk reaches it (the local side does; the
	// guest gets the client's patterns instead). The root's own ignore files
	// are the caller's to load first (LocalMatcher, RootIgnore).
	ReadIgnoreFiles bool
	// Dirs lists the directories that hold nothing synced; they count
	// toward Limits.MaxEntries.
	Dirs bool
	// Walked, when set, is told every file and directory found, the root
	// included, once the tree was listed and before any file is read.
	Walked func(files, dirs []string)
	// SkipUnreadable leaves out a file or directory this user may not read,
	// rather than failing. The result's matcher skips it too: a side that
	// only did not list it would look like it deleted it.
	SkipUnreadable bool
	// Workers hash files in parallel; 0 is GOMAXPROCS, at most 8.
	Workers int
}

// Scan walks dir inside root without following links and returns the
// manifest of every file and link the matcher keeps. Special files are
// skipped.
func Scan(ctx context.Context, root *os.Root, dir string, opts ScanOptions) (ScanResult, error) {
	var res ScanResult
	m := opts.Matcher
	if m == nil {
		m = &Matcher{}
	}
	if opts.ReadIgnoreFiles {
		// The walk adds nested .gitignore patterns: add them to a copy, so a
		// caller's matcher neither grows with each scan nor changes under
		// another goroutine reading it.
		m = m.clone()
	}
	res.Matcher, res.Rules = m, m
	if opts.Dirs {
		res.Dirs = Dirs{}
	}
	var files []pendingHash
	listed := []string{dir}
	walkErr := fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(name, dir+"/")
		if dir == "." {
			rel = name
		}
		if err != nil && opts.SkipUnreadable && name != dir && errors.Is(err, fs.ErrPermission) {
			res.skipUnreadable(rel)
			return fs.SkipDir
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == dir {
			return nil
		}
		ignored := m.IgnoredEntry(rel, d.IsDir())
		if ignored || !syncableName(d.Name()) {
			if !ignored {
				res.Skipped = append(res.Skipped, Skipped{Path: rel, Reason: SkippedName})
			}
			if _, ok := res.Dirs[path.Dir(rel)]; ok {
				res.Dirs[path.Dir(rel)] = true
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if opts.Limits.MaxEntries > 0 && len(res.Entries)+len(files)+len(res.Dirs) >= opts.Limits.MaxEntries && (opts.Dirs || !d.IsDir()) {
			return fmt.Errorf("%w: more than %d files", ErrScanLimit, opts.Limits.MaxEntries)
		}
		if d.IsDir() {
			if opts.Walked != nil {
				listed = append(listed, rel)
			}
			if opts.Dirs {
				delete(res.Dirs, path.Dir(rel))
				res.Dirs[rel] = false
			}
			if opts.ReadIgnoreFiles {
				err := readIgnoreFiles(root, name, rel, m, &res)
				if opts.SkipUnreadable && errors.Is(err, errClosedDir) {
					res.skipUnreadable(rel)
					return fs.SkipDir
				}
				return err
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while walking
			}
			if opts.SkipUnreadable && errors.Is(err, fs.ErrPermission) {
				res.skipUnreadable(rel)
				return nil
			}
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 || info.Mode().IsRegular() {
			delete(res.Dirs, path.Dir(rel))
		} else if _, ok := res.Dirs[path.Dir(rel)]; ok {
			res.Dirs[path.Dir(rel)] = true // a special file, which is skipped
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := root.Readlink(name)
			if opts.SkipUnreadable && errors.Is(err, fs.ErrPermission) {
				res.skipUnreadable(rel)
				return nil
			}
			if err != nil {
				return err
			}
			res.Entries = append(res.Entries, Entry{Path: rel, Type: TypeSymlink, Hash: HashLink(target)})
		case info.Mode().IsRegular():
			res.Bytes += info.Size()
			if opts.Limits.MaxBytes > 0 && res.Bytes > opts.Limits.MaxBytes {
				return fmt.Errorf("%w: more than %d bytes", ErrScanLimit, opts.Limits.MaxBytes)
			}
			files = append(files, pendingHash{name: name, entry: Entry{Path: rel, Type: TypeFile,
				Mode: uint32(info.Mode().Perm()), Size: info.Size()}, key: statKey(name, info)})
		}
		return nil
	})
	if walkErr != nil {
		return res, walkErr
	}
	if opts.Walked != nil {
		names := make([]string, 0, len(files)+len(res.Entries))
		for _, e := range res.Entries {
			names = append(names, e.Path)
		}
		for _, f := range files {
			names = append(names, f.entry.Path)
		}
		listed[0] = "."
		opts.Walked(names, listed)
	}
	if err := hashFiles(ctx, root, files, opts); err != nil {
		return res, err
	}
	for _, f := range files {
		if f.unreadable {
			res.skipUnreadable(f.entry.Path)
		}
		if f.entry.Hash != "" {
			res.Entries = append(res.Entries, f.entry)
		}
	}
	sort.Slice(res.Entries, func(i, j int) bool { return res.Entries[i].Path < res.Entries[j].Path })
	return res, res.excludeUnreadable()
}

// skipUnreadable leaves out rel, a file or a directory with all it holds.
func (r *ScanResult) skipUnreadable(rel string) {
	r.Skipped = append(r.Skipped, Skipped{Path: rel, Reason: SkippedUnreadable})
	delete(r.Dirs, rel)
	if _, ok := r.Dirs[path.Dir(rel)]; ok {
		r.Dirs[path.Dir(rel)] = true
	}
}

// excludeUnreadable makes Matcher, but not Rules, skip what could not be read.
func (r *ScanResult) excludeUnreadable() error {
	var lines []string
	for _, s := range r.Skipped {
		if s.Reason == SkippedUnreadable {
			lines = append(lines, "/"+escapeLine(s.Path))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	more, err := NewMatcher(lines)
	if err != nil {
		return r.Unreadable().tooMany(err)
	}
	r.Matcher = r.Rules.clone()
	if err := r.Matcher.add(more); err != nil {
		return r.Unreadable().tooMany(err)
	}
	return nil
}

// readIgnoreFiles adds the ignore files of the directory name to m.
func readIgnoreFiles(root *os.Root, name, rel string, m *Matcher, res *ScanResult) error {
	for _, base := range RootIgnoreFiles {
		data, err := readNestedIgnore(root, path.Join(name, base))
		if err != nil {
			return err
		}
		if data == nil {
			continue
		}
		if err := m.addIgnoreFile(rel, base, data); err != nil {
			return err
		}
		res.IgnoreFiles = append(res.IgnoreFiles, path.Join(rel, base))
	}
	return nil
}

func (m *Matcher) addIgnoreFile(rel, base string, data []byte) error {
	lines, err := parseIgnoreFile(rel, data, m.fold)
	if err != nil {
		return err
	}
	more, err := NewMatcher(lines)
	if err != nil {
		return fmt.Errorf("%s: %w", path.Join(rel, base), err)
	}
	if base == OwnIgnoreFile {
		m.own = append(m.own, more.patterns...)
	}
	return m.add(more)
}

// add appends the patterns of more, within the limits of a list.
func (m *Matcher) add(more *Matcher) error {
	m.patterns = append(m.patterns, more.patterns...)
	m.raw = append(m.raw, more.raw...)
	if len(m.raw) > MaxPatterns {
		return fmt.Errorf("%w: more than %d ignore patterns", ErrScanLimit, MaxPatterns)
	}
	total := 0
	for _, l := range m.raw {
		total += len(l)
	}
	if total > MaxPatternListBytes {
		return fmt.Errorf("%w: the ignore patterns total more than %d bytes once rewritten from the synced directory; sync a deeper directory", ErrScanLimit, MaxPatternListBytes)
	}
	return nil
}

type pendingHash struct {
	name  string
	entry Entry
	key   StatKey
	// unreadable: this user may not read it (ScanOptions.SkipUnreadable).
	unreadable bool
}

// hashFiles fills each pending entry's hash, from the cache when its stat
// is unchanged. A file removed since the walk is dropped (empty hash).
func hashFiles(ctx context.Context, root *os.Root, files []pendingHash, opts ScanOptions) error {
	cache, workers := opts.Cache, opts.Workers
	if workers <= 0 {
		workers = min(runtime.GOMAXPROCS(0), 8)
	}
	jobs := make(chan int)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				f := &files[i]
				if cache != nil {
					if h, ok := cache.Get(f.key); ok {
						f.entry.Hash = h
						continue
					}
				}
				h, err := HashFile(root, f.name)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if opts.SkipUnreadable && errors.Is(err, fs.ErrPermission) {
					f.unreadable = true
					continue
				}
				if err != nil {
					errs <- fmt.Errorf("hash %s: %w", f.entry.Path, err)
					return
				}
				f.entry.Hash = h
				if cache != nil {
					cache.Put(f.key, h)
				}
			}
		}()
	}
	var err error
send:
	for i := range files {
		select {
		case jobs <- i:
		case err = <-errs:
			break send
		case <-ctx.Done():
			err = ctx.Err()
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if err == nil {
		select {
		case err = <-errs:
		default:
		}
	}
	return err
}

// HashFile is the SHA-256 of a file's contents, hex.
func HashFile(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Index is a manifest keyed by path.
type Index map[string]Entry

// NewIndex indexes entries.
func NewIndex(entries []Entry) Index {
	idx := make(Index, len(entries))
	for _, e := range entries {
		idx[e.Path] = e
	}
	return idx
}

// get returns the entry at p, or nil.
func (idx Index) get(p string) *Entry {
	if e, ok := idx[p]; ok {
		return &e
	}
	return nil
}

// RootIgnoreFiles are the ignore files read in each directory, in order: a
// later file's patterns win over an earlier one's.
var RootIgnoreFiles = []string{".gitignore", OwnIgnoreFile}

// OwnIgnoreFile is Gregale's ignore file, which skips tracked files too.
const OwnIgnoreFile = ".gregaleignore"

// RootIgnore returns DefaultIgnore followed by the patterns of the root's
// .gitignore and .gregaleignore, for NewMatcher. A missing file adds none.
// A directory on a user's computer has more to skip: LocalMatcher.
func RootIgnore(root *os.Root, dir string) ([]string, error) {
	lines := append([]string(nil), DefaultIgnore...)
	for _, name := range RootIgnoreFiles {
		data, err := root.ReadFile(path.Join(dir, name))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		more, err := ParseIgnoreFile(".", data)
		if err != nil {
			return nil, err
		}
		lines = append(lines, more...)
	}
	return lines, nil
}

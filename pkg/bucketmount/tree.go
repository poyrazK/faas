package bucketmount

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// NameTTL is how long names and sizes are used without asking again
	// (api.SandboxBucketAttrCacheSec).
	NameTTL = 60 * time.Second
	// maxCachedNames bounds the names a tree remembers, in all directories.
	maxCachedNames = 100_000
)

// Entry is a name in a directory.
type Entry struct {
	Name string
	Dir  bool
	// Object is set for a file.
	Object Object
	// unsure: a later page may have a directory of this name, which hides the
	// file. "a/" sorts after "a-b", so the two can be pages apart.
	unsure bool
}

// Tree gives a bucket's keys directories. A directory path is "" or ends
// with "/".
type Tree struct {
	client *Client
	now    func() time.Time

	mu    sync.Mutex
	dirs  map[string]*directory
	names int
}

// directory is what is known of one directory.
type directory struct {
	at      time.Time
	entries map[string]Entry
	// complete: a name not in entries does not exist.
	complete bool
	// partial: entries were left out, so it can never be complete.
	partial bool
}

// NewTree reads names through client.
func NewTree(client *Client) *Tree {
	return &Tree{client: client, now: time.Now, dirs: map[string]*directory{}}
}

// maxKeyBytes is the longest key (api.MaxObjectS3ListTextBytes).
const maxKeyBytes = 1024

// validName reports whether one key segment can be a file name.
func validName(name string) bool {
	return utf8.ValidString(name) && name != "" && name != "." && name != ".." && len(name) <= 255 && !strings.ContainsAny(name, "/\x00")
}

// entriesOf turns a page listed for dir into names. A directory hides an
// object of the same name; the object "dir/" itself is not a name.
func entriesOf(dir string, page Page) []Entry {
	out := make([]Entry, 0, len(page.Dirs)+len(page.Objects))
	dirs := make(map[string]bool, len(page.Dirs))
	for _, d := range page.Dirs {
		if name := strings.TrimSuffix(strings.TrimPrefix(d, dir), "/"); validName(name) {
			dirs[name] = true
			out = append(out, Entry{Name: name, Dir: true})
		}
	}
	for _, o := range page.Objects {
		if name := strings.TrimPrefix(o.Key, dir); validName(name) && !dirs[name] {
			out = append(out, Entry{Name: name, Object: o, unsure: !page.reached(o.Key + "/")})
		}
	}
	return out
}

// reached reports whether the listing got as far as key: it would be on this
// page or an earlier one.
func (p Page) reached(key string) bool {
	return p.Cursor == "" || len(p.Objects) > 0 && p.Objects[len(p.Objects)-1].Key >= key ||
		len(p.Dirs) > 0 && p.Dirs[len(p.Dirs)-1] >= key
}

// Lookup finds name in dir, or returns ErrNotFound.
func (t *Tree) Lookup(ctx context.Context, dir, name string) (Entry, error) {
	if !validName(name) || len(dir)+len(name) > maxKeyBytes {
		return Entry{}, ErrNotFound // and storage would refuse the question
	}
	e, known, listed := t.cached(dir, name)
	if known {
		if e.Name == "" {
			return e, ErrNotFound
		}
		return e, nil
	}
	if !listed {
		// Most directories fit one page, which then answers for every name.
		page, err := t.client.List(ctx, dir, true, "", ListMax)
		if err != nil {
			return Entry{}, err
		}
		t.store(dir, entriesOf(dir, page), true, page.Cursor == "")
		if e, known, _ := t.cached(dir, name); known {
			if e.Name == "" {
				return e, ErrNotFound
			}
			return e, nil
		}
	}
	return t.probe(ctx, dir, name)
}

// probe asks for one name of a large directory.
func (t *Tree) probe(ctx context.Context, dir, name string) (Entry, error) {
	key := dir + name
	var below, exact Page
	var belowErr, exactErr error
	var wg sync.WaitGroup
	wg.Go(func() { below, belowErr = t.client.List(ctx, key+"/", false, "", 1) })
	// The key itself sorts before every longer one.
	wg.Go(func() { exact, exactErr = t.client.List(ctx, key, false, "", 1) })
	wg.Wait()
	// Not found: a key of that length cannot be, below the mount's own prefix.
	if belowErr != nil && !errors.Is(belowErr, ErrNotFound) {
		return Entry{}, belowErr
	}
	if exactErr != nil && !errors.Is(exactErr, ErrNotFound) {
		return Entry{}, exactErr
	}
	var e Entry
	switch {
	case len(below.Objects) > 0:
		e = Entry{Name: name, Dir: true}
	case len(exact.Objects) > 0 && exact.Objects[0].Key == key:
		e = Entry{Name: name, Object: exact.Objects[0]}
	default:
		return Entry{}, ErrNotFound
	}
	t.store(dir, []Entry{e}, false, false)
	return e, nil
}

// cached reports what is known of a name. known without a Name: it does not
// exist. A file that may be a directory is not known. listed: the directory's first page was read and is still fresh.
func (t *Tree) cached(dir, name string) (e Entry, known, listed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.dirs[dir]
	if d == nil || t.now().Sub(d.at) >= NameTTL {
		return Entry{}, false, false
	}
	e, ok := d.entries[name]
	return e, ok && !e.unsure || d.complete, true
}

// store adds entries to a directory and returns it. fresh starts it over;
// complete says that entries, with what it holds already, are all its names.
func (t *Tree) store(dir string, entries []Entry, fresh, complete bool) *directory {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.dirs[dir]
	if fresh || d == nil || t.now().Sub(d.at) >= NameTTL {
		t.dropLocked(dir)
		d = &directory{at: t.now(), entries: make(map[string]Entry, len(entries))}
		t.dirs[dir] = d
	}
	if t.names+len(entries) > maxCachedNames {
		for other := range t.dirs {
			if other != dir {
				t.dropLocked(other)
			}
			if t.names+len(entries) <= maxCachedNames {
				break
			}
		}
	}
	if t.names+len(entries) > maxCachedNames {
		// One very large directory: remember only the newest page, for the
		// lookups that follow it.
		t.names -= len(d.entries)
		clear(d.entries)
		d.partial = true
	}
	for _, e := range entries {
		if _, ok := d.entries[e.Name]; !ok {
			t.names++
		} else if d.entries[e.Name].Dir {
			continue
		}
		d.entries[e.Name] = e
	}
	d.complete = complete && !d.partial
	return d
}

func (t *Tree) dropLocked(dir string) {
	if d := t.dirs[dir]; d != nil {
		t.names -= len(d.entries)
		delete(t.dirs, dir)
	}
}

// Forget drops a directory's names: one of them is out of date.
func (t *Tree) Forget(dir string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dropLocked(dir)
}

// Reset drops every name.
func (t *Tree) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.dirs)
	t.names = 0
}

// Listing reads a directory page by page.
type Listing struct {
	tree   *Tree
	dir    string
	cursor string
	next   []Entry
	// held are files that a later page may show to be directories.
	held []Entry
	// into holds every page so far; nil once another reader started the
	// directory over.
	into  *directory
	first bool
	done  bool
	// known is the whole directory when it was listed without a request.
	known []Entry
}

// List starts reading dir, from what is known when that is all of it.
func (t *Tree) List(dir string) *Listing {
	l := &Listing{tree: t, dir: dir, first: true}
	t.mu.Lock()
	defer t.mu.Unlock()
	if d := t.dirs[dir]; d != nil && d.complete && t.now().Sub(d.at) < NameTTL {
		l.done = true
		for _, e := range d.entries {
			l.next = append(l.next, e)
		}
		l.known = l.next
	}
	return l
}

// Seek goes to the n-th name. Going back to the start reads the directory
// anew; any other place is counted in the order this listing gave.
func (l *Listing) Seek(ctx context.Context, n uint64) error {
	switch {
	case n == 0:
		*l = *l.tree.List(l.dir)
		return nil
	case l.known != nil:
		l.next = l.known[min(n, uint64(len(l.known))):]
		return nil
	}
	*l = Listing{tree: l.tree, dir: l.dir, first: true}
	for range n {
		if _, ok, err := l.Next(ctx); err != nil || !ok {
			return err
		}
	}
	return nil
}

// Next returns the next name. ok is false at the end.
func (l *Listing) Next(ctx context.Context) (e Entry, ok bool, err error) {
	for len(l.next) == 0 {
		if l.done {
			return Entry{}, false, nil
		}
		page, err := l.tree.client.List(ctx, l.dir, true, l.cursor, ListMax)
		if err != nil {
			return Entry{}, false, err
		}
		entries := entriesOf(l.dir, page)
		l.cursor, l.done = page.Cursor, page.Cursor == ""
		dirs := map[string]bool{}
		for _, e := range entries {
			if e.Dir {
				dirs[e.Name] = true
			}
		}
		held := l.held
		l.held = nil
		for _, e := range append(held, entries...) {
			switch {
			case !e.Dir && dirs[e.Name]:
			case e.unsure && !page.reached(l.dir+e.Name+"/"):
				l.held = append(l.held, e)
			default:
				if e.unsure {
					// Settled: a lookup of it need not ask.
					e.unsure = false
					entries = append(entries, e)
				}
				l.next = append(l.next, e)
			}
		}
		l.store(entries)
	}
	e, l.next = l.next[0], l.next[1:]
	return e, true, nil
}

// store remembers a page. The directory is complete after the last one only
// if it is still the one the first page started.
func (l *Listing) store(entries []Entry) {
	if l.first {
		l.first = false
		l.into = l.tree.store(l.dir, entries, true, l.done)
		return
	}
	l.tree.mu.Lock()
	same := l.into != nil && l.tree.dirs[l.dir] == l.into && l.tree.now().Sub(l.into.at) < NameTTL
	l.tree.mu.Unlock()
	if !same {
		l.into = nil
	}
	if d := l.tree.store(l.dir, entries, false, l.done && same); d != l.into {
		l.into = nil
	}
}

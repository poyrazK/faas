package ext4read

import (
	"context"
	"errors"
	"path"
	"time"
)

// adr: 20261228053000 amendment 1 — what changed between two stored versions
// of a volume, found without reading a file's bytes.

// Change is a path that two versions of a volume hold differently: From is
// nil for one that was added and To for one that was removed. A directory
// that was added or removed stands for all that is in it.
type Change struct {
	Path     string
	From, To *Info
}

// diffPage is how many names of a directory a comparison holds at once.
const diffPage = 1000

// Diff calls each for every change from from to to at and beneath p, in the
// order of their names, until each returns false. It looks at scan entries of
// each version at most, and until deadline, and then reports whole as false.
//
// A file whose inode, size, times, owner, mode and generation are the same is
// the same: a write by a kernel moves its change time, and one by guestdisk
// its generation.
func Diff(ctx context.Context, from, to *FS, p string, scan int, deadline time.Time, each func(Change) bool) (whole bool, err error) {
	d := &differ{from: from, to: to, scan: scan, deadline: deadline, each: each, whole: true}
	p = path.Clean("/" + p)
	a, err := from.find(ctx, p)
	if err != nil {
		return false, err
	}
	b, err := to.find(ctx, p)
	if err != nil {
		return false, err
	}
	if a == nil && b == nil {
		return false, ErrNotFound
	}
	if err := d.compare(ctx, p, a, b, 0); err != nil {
		return false, err
	}
	return d.whole, nil
}

// find is the inode at p, nil when nothing is there.
func (f *FS) find(ctx context.Context, p string) (*inode, error) {
	n, err := f.walk(ctx, p)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotDirectory) {
		return nil, nil
	}
	return n, err
}

type differ struct {
	from, to *FS
	scan     int
	deadline time.Time
	each     func(Change) bool
	whole    bool
	done     bool
}

// stop ends the comparison before all of it was seen.
func (d *differ) stop() { d.whole, d.done = false, true }

func (d *differ) compare(ctx context.Context, p string, a, b *inode, depth int) error {
	if a != nil && b != nil && a.kind() == b.kind() {
		same, err := d.same(ctx, a, b)
		if err != nil {
			return err
		}
		if !same {
			if err := d.report(ctx, p, a, b); err != nil {
				return err
			}
		}
		if a.kind() == typeDir && !d.done {
			return d.compareDirs(ctx, p, a, b, depth)
		}
		return nil
	}
	return d.report(ctx, p, a, b)
}

// same reports whether two inodes of one kind are the same file. A
// directory's times say only that its names changed, which are compared.
func (d *differ) same(ctx context.Context, a, b *inode) (bool, error) {
	if a.mode != b.mode || a.uid != b.uid || a.gid != b.gid {
		return false, nil
	}
	switch a.kind() {
	case typeDir:
		return true, nil
	case typeSymlink:
		x, err := d.from.info(ctx, "", a)
		if err != nil {
			return false, err
		}
		y, err := d.to.info(ctx, "", b)
		return x.Target == y.Target, err
	}
	return a.ino == b.ino && a.size == b.size && a.generation == b.generation && a.mtime.Equal(b.mtime) && a.ctime.Equal(b.ctime), nil
}

func (d *differ) report(ctx context.Context, p string, a, b *inode) error {
	c := Change{Path: p}
	for _, side := range []struct {
		fs  *FS
		n   *inode
		out **Info
	}{{d.from, a, &c.From}, {d.to, b, &c.To}} {
		if side.n == nil {
			continue
		}
		i, err := side.fs.info(ctx, path.Base(p), side.n)
		if err != nil {
			return err
		}
		*side.out = &i
	}
	if !d.each(c) {
		d.stop()
	}
	return nil
}

// compareDirs merges the names of two directories.
func (d *differ) compareDirs(ctx context.Context, p string, a, b *inode, depth int) error {
	if depth >= maxPathParts {
		d.stop() // a loop, or deeper than a path can name
		return nil
	}
	left, right := &dirNames{fs: d.from, dir: a, more: true}, &dirNames{fs: d.to, dir: b, more: true}
	for {
		x, err := left.peek(ctx)
		if err != nil {
			return err
		}
		y, err := right.peek(ctx)
		if err != nil {
			return err
		}
		if x == nil && y == nil {
			return nil
		}
		if d.scan--; d.scan < 0 || time.Now().After(d.deadline) {
			d.stop()
			return nil
		}
		var name string
		var na, nb *inode
		if x != nil && (y == nil || x.Name <= y.Name) {
			name = x.Name
			if na, err = left.take(ctx); err != nil {
				return err
			}
		}
		if y != nil && (x == nil || y.Name <= x.Name) {
			name = y.Name
			if nb, err = right.take(ctx); err != nil {
				return err
			}
		}
		if err := d.compare(ctx, path.Join(p, name), na, nb, depth+1); err != nil || d.done {
			return err
		}
	}
}

// dirNames is a directory's names in order, a page at a time.
type dirNames struct {
	fs   *FS
	dir  *inode
	page []Entry
	last string
	more bool
}

func (n *dirNames) peek(ctx context.Context) (*Entry, error) {
	if len(n.page) == 0 && n.more {
		var err error
		if n.page, n.more, err = n.fs.entries(ctx, n.dir, n.last, diffPage); err != nil {
			return nil, err
		}
	}
	if len(n.page) == 0 {
		return nil, nil
	}
	return &n.page[0], nil
}

func (n *dirNames) take(ctx context.Context) (*inode, error) {
	e := n.page[0]
	n.page, n.last = n.page[1:], e.Name
	return n.fs.inode(ctx, e.ino)
}

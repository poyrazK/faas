package bucketmount

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// Mount shows the bucket behind client at dir, owned by uid. The caller
// waits on the server and unmounts it.
func Mount(dir string, uid uint32, client *Client) (*Mounted, error) {
	m := &mount{client: client, tree: NewTree(client), memory: NewMemory(), uid: uid, started: time.Now()}
	root := &dirNode{mount: m}
	server, err := fs.Mount(dir, root, &fs.Options{
		UID: uid, GID: uid,
		MountOptions: fuse.MountOptions{
			// PID 1's child mounts by itself: customer images have no
			// fusermount.
			DirectMountStrict: true, DirectMountFlags: syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOATIME,
			AllowOther: true, Options: []string{"default_permissions"},
			FsName: "bucket", Name: "gregale", MaxWrite: MinRead, MaxReadAhead: MinRead, MaxBackground: 32,
			DisableXAttrs: true,
			// A file's node is one version of the object, so its cached
			// pages never go stale.
			ExplicitDataCacheControl: true,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mount bucket at %s: %w", dir, err)
	}
	return &Mounted{Server: server, root: root}, nil
}

// Mounted is a bucket shown as a folder.
type Mounted struct {
	*fuse.Server
	root *dirNode
}

// Refresh forgets every name and size: after a pause they can be any age.
// Open files keep their version.
func (m *Mounted) Refresh() {
	m.root.mount.tree.Reset()
	m.root.mount.epoch.Add(1)
	for name := range m.root.Children() {
		_ = m.root.NotifyEntry(name)
	}
}

type mount struct {
	client  *Client
	tree    *Tree
	memory  *Memory
	uid     uint32
	started time.Time
	// epoch counts refreshes; a version checked in an older one is checked
	// again.
	epoch atomic.Int64
}

func errno(err error) syscall.Errno {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, ErrNotFound):
		return syscall.ENOENT
	case errors.Is(err, ErrChanged):
		return syscall.ESTALE
	case errors.Is(err, ErrDenied):
		return syscall.EACCES
	case errors.Is(err, ErrLimit):
		return syscall.EDQUOT
	case errors.Is(err, context.Canceled):
		return syscall.EINTR
	}
	return syscall.EIO
}

func inode(parts ...string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(parts, "\x00")))
	// 1 is the root, and the top bits are go-fuse's own numbers.
	return h.Sum64()>>2 | 2
}

type dirNode struct {
	fs.Inode
	mount *mount
	path  string // "" or ends with "/"
}

var (
	_ fs.NodeLookuper       = (*dirNode)(nil)
	_ fs.NodeOpendirHandler = (*dirNode)(nil)
	_ fs.NodeGetattrer      = (*dirNode)(nil)
	_ fs.NodeGetattrer      = (*fileNode)(nil)
	_ fs.NodeOpener         = (*fileNode)(nil)
	_ fs.FileReaddirenter   = (*dirHandle)(nil)
	_ fs.FileSeekdirer      = (*dirHandle)(nil)
	_ fs.FileReader         = (*file)(nil)
	_ fs.FileReleaser       = (*file)(nil)
)

func (d *dirNode) attr(out *fuse.Attr) {
	out.Mode, out.Nlink = 0o555, 2
	out.Uid, out.Gid = d.mount.uid, d.mount.uid
	out.SetTimes(&d.mount.started, &d.mount.started, &d.mount.started)
}

func (d *dirNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	d.attr(&out.Attr)
	out.SetTimeout(NameTTL)
	return 0
}

func (d *dirNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	e, err := d.mount.tree.Lookup(ctx, d.path, name)
	if err != nil {
		return nil, errno(err)
	}
	out.SetEntryTimeout(NameTTL)
	out.SetAttrTimeout(NameTTL)
	if e.Dir {
		child := &dirNode{mount: d.mount, path: d.path + name + "/"}
		child.attr(&out.Attr)
		return d.NewInode(ctx, child, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: inode("d", child.path)}), 0
	}
	child := &fileNode{mount: d.mount, dir: d.path, object: e.Object}
	child.attr(&out.Attr)
	return d.NewInode(ctx, child, fs.StableAttr{Mode: syscall.S_IFREG,
		Ino: inode("f", e.Object.Key, e.Object.ETag, e.Object.Modified.String())}), 0
}

// OpendirHandle returns a handle of our own, not a fs.DirStream: a DirStream
// does not get the reading call's context, so a listing could not be
// interrupted.
func (d *dirNode) OpendirHandle(context.Context, uint32) (fs.FileHandle, uint32, syscall.Errno) {
	return &dirHandle{list: d.mount.tree.List(d.path)}, 0, 0
}

// dirHandle reads a directory's pages as the kernel asks for names. go-fuse
// calls it for one request at a time.
type dirHandle struct {
	list *Listing
	off  uint64 // names handed out
}

func (h *dirHandle) Readdirent(ctx context.Context) (*fuse.DirEntry, syscall.Errno) {
	e, ok, err := h.list.Next(ctx)
	if err != nil {
		return nil, errno(err)
	}
	if !ok {
		return nil, 0
	}
	h.off++
	mode := uint32(syscall.S_IFREG)
	if e.Dir {
		mode = syscall.S_IFDIR
	}
	return &fuse.DirEntry{Name: e.Name, Mode: mode, Off: h.off}, 0
}

// Seekdir serves rewinddir and seekdir.
func (h *dirHandle) Seekdir(ctx context.Context, off uint64) syscall.Errno {
	if err := h.list.Seek(ctx, off); err != nil {
		return errno(err)
	}
	h.off = off
	return 0
}

// fileNode is one version of an object.
type fileNode struct {
	fs.Inode
	mount  *mount
	dir    string
	object Object

	mu      sync.Mutex
	checked time.Time // when the bucket last confirmed the version
	epoch   int64     // mount.epoch at that time
}

func (f *fileNode) attr(out *fuse.Attr) {
	out.Mode, out.Nlink = 0o444, 1
	out.Uid, out.Gid = f.mount.uid, f.mount.uid
	out.Size = uint64(max(0, f.object.Size)) //nolint:gosec // G115: not negative.
	out.Blocks, out.Blksize = (out.Size+511)/512, MinRead
	out.SetTimes(&f.object.Modified, &f.object.Modified, &f.object.Modified)
}

func (f *fileNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	f.attr(&out.Attr)
	out.SetTimeout(NameTTL)
	return 0
}

// Open confirms the version. When it is gone the kernel gets ESTALE, looks
// the name up again and opens the new one, so the program sees no error.
func (f *fileNode) Open(ctx context.Context, _ uint32) (fs.FileHandle, uint32, syscall.Errno) {
	r := NewReader(f.mount.client, f.mount.memory, f.object)
	epoch := f.mount.epoch.Load()
	f.mu.Lock()
	fresh := !f.checked.IsZero() && f.epoch == epoch && time.Since(f.checked) < NameTTL
	f.mu.Unlock()
	if !fresh {
		if err := r.Start(ctx); err != nil {
			r.Close()
			if errors.Is(err, ErrChanged) || errors.Is(err, ErrNotFound) {
				f.mount.tree.Forget(f.dir)
				return nil, 0, syscall.ESTALE
			}
			return nil, 0, errno(err)
		}
		f.mu.Lock()
		f.checked, f.epoch = time.Now(), epoch
		f.mu.Unlock()
	}
	return &file{node: f, reader: r}, fuse.FOPEN_KEEP_CACHE, 0
}

type file struct {
	node   *fileNode
	reader *Reader
}

func (h *file) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, err := h.reader.ReadAt(ctx, dest, off)
	if err != nil {
		if errors.Is(err, ErrChanged) || errors.Is(err, ErrNotFound) {
			h.node.mu.Lock()
			h.node.checked = time.Time{}
			h.node.mu.Unlock()
			h.node.mount.tree.Forget(h.node.dir)
			return nil, syscall.ESTALE
		}
		return nil, errno(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *file) Release(context.Context) syscall.Errno {
	h.reader.Close()
	return 0
}

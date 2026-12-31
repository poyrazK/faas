// Package ext4read lists and reads files of an ext4 image without mounting
// it and without writing to it (ADR-20261228053000 §2).
//
// The image was written by a guest that is root in its microVM, so every
// field is hostile: each offset, count and length is checked before use,
// every walk is bounded, and a malformed image is an error. Nothing here
// reaches a kernel or C parser. An image cloned from a running guest has a
// journal still to be replayed; the reader overlays the committed blocks in
// memory instead (journal.go).
package ext4read

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"time"
)

var (
	// ErrNotFound: no such file or directory.
	ErrNotFound = errors.New("no such file or directory")
	// ErrNotDirectory: a path component is not a directory. Symlinks are
	// not followed: their targets name the guest's tree, not the volume's.
	ErrNotDirectory = errors.New("not a directory")
	// ErrNotRegular: the path is not a regular file.
	ErrNotRegular = errors.New("not a regular file")
	// ErrCorrupt: the image contradicts itself.
	ErrCorrupt = errors.New("the filesystem is damaged")
	// ErrUnsupported: the image uses a feature this reader does not read.
	ErrUnsupported = errors.New("the filesystem uses an unsupported feature")
	// ErrTooLarge: a directory above maxDirBytes.
	ErrTooLarge = errors.New("the directory is too large to list")
)

func corrupt(format string, args ...any) error {
	return fmt.Errorf("ext4read: %w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
}

func unsupported(format string, args ...any) error {
	return fmt.Errorf("ext4read: %w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// Source is the image. ReadAt fills p from off or fails.
type Source interface {
	ReadAt(ctx context.Context, p []byte, off int64) error
}

const (
	superOffset = 1024
	superSize   = 1024
	superMagic  = 0xEF53

	compatHasJournal    = 0x4
	compatFastCommit    = 0x400
	incompatFiletype    = 0x2
	incompatRecover     = 0x4
	incompatMetaBG      = 0x10
	incompatExtents     = 0x40
	incompat64Bit       = 0x80
	incompatMMP         = 0x100
	incompatFlexBG      = 0x200
	incompatEAInode     = 0x400
	incompatCsumSeed    = 0x2000
	incompatLargeDir    = 0x4000
	incompatInlineData  = 0x8000
	roCompatSparseSuper = 0x1

	// Inline data is refused per inode, so other files stay readable.
	incompatReadable = incompatFiletype | incompatRecover | incompatMetaBG | incompatExtents | incompat64Bit |
		incompatMMP | incompatFlexBG | incompatEAInode | incompatCsumSeed | incompatLargeDir | incompatInlineData

	inodeExtents    = 0x80000
	inodeInlineData = 0x10000000
	inodeEncrypted  = 0x800

	rootInode       = 2
	maxExtentDepth  = 5
	maxDirBytes     = 64 << 20
	maxSymlinkBytes = 4096
	maxPathParts    = 128
	maxFileBytes    = 16 << 40
)

type super struct {
	inodes         uint32
	blocks         uint64
	firstBlock     uint32
	blockSize      int64
	blocksPerGroup uint32
	inodesPerGroup uint32
	inodeSize      int64
	descSize       int64
	compat         uint32
	incompat       uint32
	roCompat       uint32
	journalInode   uint32
	firstMetaBG    uint32
}

func parseSuper(b []byte) (super, error) {
	le := binary.LittleEndian
	if le.Uint16(b[0x38:]) != superMagic {
		return super{}, corrupt("no ext4 superblock")
	}
	s := super{inodes: le.Uint32(b), blocks: uint64(le.Uint32(b[4:])), firstBlock: le.Uint32(b[0x14:]),
		blocksPerGroup: le.Uint32(b[0x20:]), inodesPerGroup: le.Uint32(b[0x28:]), inodeSize: int64(le.Uint16(b[0x58:])),
		compat: le.Uint32(b[0x5C:]), incompat: le.Uint32(b[0x60:]), roCompat: le.Uint32(b[0x64:]),
		journalInode: le.Uint32(b[0xE0:]), firstMetaBG: le.Uint32(b[0x104:]), descSize: 32}
	if bad := s.incompat &^ incompatReadable; bad != 0 {
		return super{}, unsupported("features %#x", bad)
	}
	logSize := le.Uint32(b[0x18:])
	if logSize > 2 {
		return super{}, unsupported("a block size above 4096")
	}
	s.blockSize = 1024 << logSize
	if le.Uint32(b[0x4C:]) == 0 {
		s.inodeSize = 128
	}
	if s.incompat&incompat64Bit != 0 {
		s.blocks |= uint64(le.Uint32(b[0x150:])) << 32
		s.descSize = int64(le.Uint16(b[0xFE:]))
	}
	switch {
	case s.inodeSize < 128 || s.inodeSize > s.blockSize || s.inodeSize&(s.inodeSize-1) != 0:
		return super{}, corrupt("inode size %d", s.inodeSize)
	case s.descSize < 32 || s.descSize > 1024 || s.descSize&(s.descSize-1) != 0:
		return super{}, corrupt("descriptor size %d", s.descSize)
	case s.incompat&incompat64Bit != 0 && s.descSize < 64:
		return super{}, corrupt("descriptor size %d with 64-bit blocks", s.descSize)
	case s.blocksPerGroup == 0 || s.inodesPerGroup == 0:
		return super{}, corrupt("empty block groups")
	case s.blocks == 0 || s.blocks > uint64(math.MaxInt64/s.blockSize):
		return super{}, corrupt("%d blocks", s.blocks)
	case uint64(s.firstBlock) >= s.blocks:
		return super{}, corrupt("first block %d", s.firstBlock)
	}
	return s, nil
}

// FS is an opened image. Its methods may be called at once if the Source
// allows it.
type FS struct {
	src Source
	sb  super
	// replayed maps a block to the journal's newest committed copy of it.
	replayed map[uint64]journalCopy
}

// Open reads the image's superblock and, when a guest had it mounted, its
// journal.
func Open(ctx context.Context, src Source) (*FS, error) {
	f := &FS{src: src}
	raw := make([]byte, superSize)
	if err := src.ReadAt(ctx, raw, superOffset); err != nil {
		return nil, fmt.Errorf("ext4read: superblock: %w", err)
	}
	var err error
	if f.sb, err = parseSuper(raw); err != nil {
		return nil, err
	}
	if f.sb.incompat&incompatRecover == 0 {
		return f, nil
	}
	if f.sb.compat&compatHasJournal == 0 || f.sb.journalInode == 0 {
		return nil, corrupt("a journal to replay but none present")
	}
	if f.sb.compat&compatFastCommit != 0 {
		return nil, unsupported("a fast-commit journal")
	}
	if f.replayed, err = f.readJournal(ctx); err != nil {
		return nil, err
	}
	// The journal may hold a newer superblock: a filesystem grown online.
	if err := f.readBytes(ctx, raw, superOffset); err != nil {
		return nil, err
	}
	size := f.sb.blockSize
	if f.sb, err = parseSuper(raw); err != nil {
		return nil, err
	}
	if f.sb.blockSize != size {
		return nil, corrupt("the journal changes the block size")
	}
	return f, nil
}

// readBytes reads metadata or data at a byte offset, newest copy first.
func (f *FS) readBytes(ctx context.Context, p []byte, off int64) error {
	bs := f.sb.blockSize
	if off < 0 || int64(len(p)) > math.MaxInt64-off || uint64((off+int64(len(p))+bs-1)/bs) > f.sb.blocks {
		return corrupt("a read of block %d, past the end", off/bs)
	}
	if len(f.replayed) == 0 {
		return f.src.ReadAt(ctx, p, off)
	}
	for len(p) > 0 {
		block := uint64(off / bs)
		n := min(bs-off%bs, int64(len(p)))
		copied, ok := f.replayed[block]
		if !ok {
			// As many blocks as the journal does not hold, in one read.
			for n < int64(len(p)) {
				if _, held := f.replayed[uint64((off+n)/bs)]; held {
					break
				}
				n = min(n+bs, int64(len(p)))
			}
			if err := f.src.ReadAt(ctx, p[:n], off); err != nil {
				return err
			}
		} else {
			raw := make([]byte, bs)
			if err := f.src.ReadAt(ctx, raw, int64(copied.block)*bs); err != nil { //nolint:gosec // G115: below sb.blocks.
				return err
			}
			if copied.escaped {
				binary.BigEndian.PutUint32(raw, journalMagic)
			}
			copy(p[:n], raw[off%bs:])
		}
		p, off = p[n:], off+n
	}
	return nil
}

func (f *FS) readBlock(ctx context.Context, block uint64) ([]byte, error) {
	if block == 0 || block >= f.sb.blocks {
		return nil, corrupt("block %d of %d", block, f.sb.blocks)
	}
	b := make([]byte, f.sb.blockSize)
	return b, f.readBytes(ctx, b, int64(block)*f.sb.blockSize) //nolint:gosec // G115: below sb.blocks.
}

// hasSuper reports whether a group starts with a superblock copy.
func (s super) hasSuper(group uint64) bool {
	if group <= 1 || s.roCompat&roCompatSparseSuper == 0 {
		return true
	}
	for _, base := range []uint64{3, 5, 7} {
		n := base
		for n < group {
			n *= base
		}
		if n == group {
			return true
		}
	}
	return false
}

// descriptor returns the byte offset of a block group's descriptor.
func (s super) descriptor(group uint64) uint64 {
	bs, size := uint64(s.blockSize), uint64(s.descSize) //nolint:gosec // G115: small positives.
	perBlock := bs / size
	table := group / perBlock
	block := uint64(s.firstBlock) + 1 + table
	if s.incompat&incompatMetaBG != 0 && table >= uint64(s.firstMetaBG) {
		first := table * perBlock
		block = uint64(s.firstBlock) + first*uint64(s.blocksPerGroup)
		if s.hasSuper(first) {
			block++
		}
	}
	return block*bs + group%perBlock*size
}

type inode struct {
	ino          uint32
	mode         uint16
	uid, gid     uint32
	size         int64
	flags        uint32
	generation   uint32
	mtime, ctime time.Time
	block        [60]byte
}

const (
	typeMask    = 0xF000
	typeFIFO    = 0x1000
	typeChar    = 0x2000
	typeDir     = 0x4000
	typeBlock   = 0x6000
	typeRegular = 0x8000
	typeSymlink = 0xA000
	typeSocket  = 0xC000
)

func (n *inode) kind() uint16 { return n.mode & typeMask }

func (f *FS) inode(ctx context.Context, ino uint32) (*inode, error) {
	if ino == 0 || ino > f.sb.inodes {
		return nil, corrupt("inode %d of %d", ino, f.sb.inodes)
	}
	group, index := (ino-1)/f.sb.inodesPerGroup, (ino-1)%f.sb.inodesPerGroup
	desc := make([]byte, f.sb.descSize)
	if err := f.readBytes(ctx, desc, int64(f.sb.descriptor(uint64(group)))); err != nil { //nolint:gosec // G115: readBytes refuses a wrapped offset.
		return nil, err
	}
	le := binary.LittleEndian
	table := uint64(le.Uint32(desc[8:]))
	if f.sb.incompat&incompat64Bit != 0 {
		table |= uint64(le.Uint32(desc[0x28:])) << 32
	}
	if table == 0 || table >= f.sb.blocks {
		return nil, corrupt("inode table at block %d", table)
	}
	raw := make([]byte, f.sb.inodeSize)
	if err := f.readBytes(ctx, raw, int64(table)*f.sb.blockSize+int64(index)*f.sb.inodeSize); err != nil { //nolint:gosec // G115: table is below sb.blocks.
		return nil, err
	}
	n := &inode{ino: ino, generation: le.Uint32(raw[0x64:]), mode: le.Uint16(raw), uid: uint32(le.Uint16(raw[2:])) | uint32(le.Uint16(raw[0x78:]))<<16,
		gid: uint32(le.Uint16(raw[0x18:])) | uint32(le.Uint16(raw[0x7A:]))<<16, flags: le.Uint32(raw[0x20:])}
	size := uint64(le.Uint32(raw[4:])) | uint64(le.Uint32(raw[0x6C:]))<<32
	if size > maxFileBytes {
		return nil, corrupt("a file of %d bytes", size)
	}
	n.size = int64(size) //nolint:gosec // G115: checked above.
	n.ctime = f.inodeTime(raw, 0x0C, 0x84)
	n.mtime = f.inodeTime(raw, 0x10, 0x88)
	copy(n.block[:], raw[0x28:])
	return n, nil
}

// inodeTime reads a time whose seconds are at at, and whose nanoseconds and
// further seconds are at extra in an inode large enough for them.
func (f *FS) inodeTime(raw []byte, at, extra int) time.Time {
	le := binary.LittleEndian
	sec, nsec := int64(int32(le.Uint32(raw[at:]))), int64(0) //nolint:gosec // G115: ext4 seconds are signed.
	if end := extra + 4; f.sb.inodeSize >= int64(end) && int(le.Uint16(raw[0x80:])) >= end-0x80 {
		x := le.Uint32(raw[extra:])
		sec += int64(x&3) << 32
		nsec = min(int64(x>>2), 999_999_999)
	}
	return time.Unix(sec, nsec).UTC()
}

// run is a stretch of a file: blocks [start, start+count) at phys, or a
// hole when phys is 0.
type run struct {
	start, count uint64
	phys         uint64
}

// lookup finds the stretch of n that holds logical block lblk.
func (f *FS) lookup(ctx context.Context, n *inode, lblk uint64) (run, error) {
	le := binary.LittleEndian
	node, end := n.block[:], uint64(1)<<32
	depth := -1
	for {
		if le.Uint16(node) != 0xF30A {
			return run{}, corrupt("an extent node without its magic")
		}
		entries, d := int(le.Uint16(node[2:])), int(le.Uint16(node[6:]))
		if entries > len(node)/12-1 || d > maxExtentDepth || depth >= 0 && d != depth-1 {
			return run{}, corrupt("an extent node of %d entries at depth %d", entries, d)
		}
		depth = d
		at := -1
		for i := range entries {
			start := uint64(le.Uint32(node[12+12*i:]))
			if start > lblk {
				end = min(end, start)
				break
			}
			at = i
		}
		hole := run{start: lblk, count: end - lblk}
		if at < 0 {
			return hole, nil
		}
		e := node[12+12*at:]
		if depth > 0 {
			var err error
			if node, err = f.readBlock(ctx, uint64(le.Uint32(e[4:]))|uint64(le.Uint16(e[8:]))<<32); err != nil {
				return run{}, err
			}
			continue
		}
		start, count := uint64(le.Uint32(e)), uint64(le.Uint16(e[4:]))
		phys := uint64(le.Uint32(e[8:])) | uint64(le.Uint16(e[6:]))<<32
		unwritten := count > 32768
		if unwritten {
			count -= 32768
		}
		if lblk >= start+count {
			return hole, nil
		}
		if unwritten {
			return run{start: lblk, count: start + count - lblk}, nil
		}
		if phys == 0 || phys >= f.sb.blocks || count > f.sb.blocks-phys {
			return run{}, corrupt("an extent at block %d", phys)
		}
		return run{start: lblk, count: start + count - lblk, phys: phys + lblk - start}, nil
	}
}

// readInode reads file bytes at off; the caller keeps within the size.
func (f *FS) readInode(ctx context.Context, n *inode, p []byte, off int64) error {
	switch {
	case n.flags&inodeEncrypted != 0:
		return unsupported("an encrypted file")
	case n.flags&inodeInlineData != 0:
		return unsupported("a file stored in its inode")
	case n.flags&inodeExtents == 0:
		return unsupported("a file without extents")
	}
	bs := f.sb.blockSize
	for len(p) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := f.lookup(ctx, n, uint64(off/bs)) //nolint:gosec // G115: off is not negative.
		if err != nil {
			return err
		}
		size := int64(min(r.count, 1<<32))*bs - off%bs //nolint:gosec // G115: bounded by the min.
		size = min(size, int64(len(p)))
		if r.phys == 0 {
			clear(p[:size])
		} else if err := f.readBytes(ctx, p[:size], int64(r.phys)*bs+off%bs); err != nil { //nolint:gosec // G115: below sb.blocks.
			return err
		}
		p, off = p[size:], off+size
	}
	return nil
}

// Entry is one name in a directory.
type Entry struct {
	Name string
	ino  uint32
}

// readDir calls each for every name in n but "." and ".."; each returns
// false to stop.
func (f *FS) readDir(ctx context.Context, n *inode, each func(Entry) bool) error {
	if n.kind() != typeDir {
		return ErrNotDirectory
	}
	bs := f.sb.blockSize
	if n.size > maxDirBytes {
		return ErrTooLarge
	}
	if n.size%bs != 0 {
		return corrupt("a directory of %d bytes", n.size)
	}
	le := binary.LittleEndian
	block := make([]byte, bs)
	for off := int64(0); off < n.size; off += bs {
		if err := f.readInode(ctx, n, block, off); err != nil {
			return err
		}
		for at := 0; at < len(block); {
			rest := block[at:]
			if len(rest) < 8 {
				return corrupt("a directory entry past its block")
			}
			ino, size, nameLen := le.Uint32(rest), int(le.Uint16(rest[4:])), int(rest[6])
			if size == 0 && at == 0 && ino == 0 {
				break // a hole in the directory
			}
			if size < 8 || size%4 != 0 || size > len(rest) || nameLen > size-8 {
				return corrupt("a directory entry of %d bytes", size)
			}
			if name := string(rest[8 : 8+nameLen]); ino != 0 && nameLen > 0 && name != "." && name != ".." {
				if strings.ContainsAny(name, "/\x00") {
					return corrupt("a name with a slash")
				}
				if !each(Entry{Name: name, ino: ino}) {
					return nil
				}
			}
			at += size
		}
	}
	return nil
}

// walk finds the inode at p, a path from the volume's root.
func (f *FS) walk(ctx context.Context, p string) (*inode, error) {
	n, err := f.inode(ctx, rootInode)
	if err != nil {
		return nil, err
	}
	clean := strings.Trim(path.Clean("/"+p), "/")
	if clean == "" {
		return n, nil
	}
	parts := strings.Split(clean, "/")
	if len(parts) > maxPathParts {
		return nil, ErrNotFound
	}
	for _, part := range parts {
		var ino uint32
		if err := f.readDir(ctx, n, func(e Entry) bool {
			if e.Name == part {
				ino = e.ino
			}
			return ino == 0
		}); err != nil {
			return nil, err
		}
		if ino == 0 {
			return nil, ErrNotFound
		}
		if n, err = f.inode(ctx, ino); err != nil {
			return nil, err
		}
	}
	return n, nil
}

// Info describes a file.
type Info struct {
	Name string
	// Type is "file", "dir", "symlink" or "other".
	Type     string
	Mode     uint32 // permission bits, 07777
	UID, GID uint32
	Size     int64
	ModTime  time.Time
	// Target is a symlink's.
	Target string
}

func (f *FS) info(ctx context.Context, name string, n *inode) (Info, error) {
	i := Info{Name: name, Type: "other", Mode: uint32(n.mode) & 0o7777, UID: n.uid, GID: n.gid, Size: n.size, ModTime: n.mtime}
	switch n.kind() {
	case typeRegular:
		i.Type = "file"
	case typeDir:
		i.Type = "dir"
	case typeSymlink:
		i.Type = "symlink"
		switch {
		case n.size < int64(len(n.block)) && n.flags&inodeExtents == 0:
			i.Target = string(n.block[:n.size])
		case n.size > maxSymlinkBytes:
			return Info{}, corrupt("a symlink of %d bytes", n.size)
		default:
			b := make([]byte, n.size)
			if err := f.readInode(ctx, n, b, 0); err != nil {
				return Info{}, err
			}
			i.Target = string(b)
		}
	case typeFIFO, typeChar, typeBlock, typeSocket:
	default:
		return Info{}, corrupt("an inode of mode %o", n.mode)
	}
	return i, nil
}

// Stat describes the file at p, itself and not a symlink's target.
func (f *FS) Stat(ctx context.Context, p string) (Info, error) {
	n, err := f.walk(ctx, p)
	if err != nil {
		return Info{}, err
	}
	return f.info(ctx, path.Base(path.Clean("/"+p)), n)
}

// Entries lists the first limit names after after in the directory at p, by
// name, and whether more follow. It holds a few times limit names, however
// many the directory has.
func (f *FS) Entries(ctx context.Context, p, after string, limit int) (out []Entry, more bool, err error) {
	n, err := f.walk(ctx, p)
	if err != nil {
		return nil, false, err
	}
	return f.entries(ctx, n, after, limit)
}

func (f *FS) entries(ctx context.Context, n *inode, after string, limit int) (out []Entry, more bool, err error) {
	keep := max(limit, 1) + 1
	trim := func() {
		slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
		if len(out) > keep {
			clear(out[keep:])
			out = out[:keep]
		}
	}
	if err := f.readDir(ctx, n, func(e Entry) bool {
		if e.Name > after {
			if out = append(out, e); len(out) >= 4*keep {
				trim()
			}
		}
		return true
	}); err != nil {
		return nil, false, err
	}
	trim()
	if len(out) == keep {
		return out[:keep-1], true, nil
	}
	return out, false, nil
}

// EntryInfo describes an entry Entries returned.
func (f *FS) EntryInfo(ctx context.Context, e Entry) (Info, error) {
	n, err := f.inode(ctx, e.ino)
	if err != nil {
		return Info{}, err
	}
	return f.info(ctx, e.Name, n)
}

// File is an open regular file.
type File struct {
	fs *FS
	n  *inode
	Info
}

// OpenFile opens the regular file at p.
func (f *FS) OpenFile(ctx context.Context, p string) (*File, error) {
	n, err := f.walk(ctx, p)
	if err != nil {
		return nil, err
	}
	if n.kind() != typeRegular {
		return nil, ErrNotRegular
	}
	info, err := f.info(ctx, path.Base(path.Clean("/"+p)), n)
	if err != nil {
		return nil, err
	}
	return &File{fs: f, n: n, Info: info}, nil
}

// ReadAt fills p from off, or returns io.EOF with the bytes before the end.
func (f *File) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("ext4read: negative offset")
	}
	if off >= f.n.size {
		return 0, io.EOF
	}
	n := min(int64(len(p)), f.n.size-off)
	if err := f.fs.readInode(ctx, f.n, p[:n], off); err != nil {
		return 0, err
	}
	if n < int64(len(p)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

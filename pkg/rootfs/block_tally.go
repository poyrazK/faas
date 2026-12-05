package rootfs

import (
	pathpkg "path"
	"strings"
)

// BlockTally adds up what a tree takes in an ext4 image in whole blocks and
// inodes, the way mkfs.ext4 -d lays it out: each regular file its blocks,
// each symlink whose target does not fit in its inode one block, and each
// directory the blocks its entries fill. InspectStaging tallies a staged
// tree; a caller that only knows the paths it will stage (the Nitro output
// split) tallies those, so both reach the same admission answer.
//
// Paths are slash-separated and relative to the image root; a file's
// directories are added as they appear.
type BlockTally struct {
	fileBytes int64
	entries   int64
	// dirents is each directory's entry bytes, "." and ".." included.
	dirents map[string]int64
}

const (
	// fastSymlinkMax is the longest symlink target ext4 keeps in the inode
	// itself; a longer one takes a data block.
	fastSymlinkMax = 59
	// direntHeaderBytes is an ext4 directory entry's fixed part (inode,
	// record length, name length, file type); the name follows, and the
	// record is padded to 4 bytes.
	direntHeaderBytes = 8
	// emptyDirentBytes is a new directory's "." and ".." entries.
	emptyDirentBytes = 24
	// dxRootLimit is the leaves an htree root block indexes: the block
	// less its "." and ".." entries and root info, at 8 bytes an entry.
	dxRootLimit = (ext4BlockBytes - 32) / 8
	// dxNodeLimit is the leaves a second-level index block indexes: the
	// block less its empty dirent header, at 8 bytes an entry.
	dxNodeLimit = (ext4BlockBytes - 8) / 8
)

// Dir records a directory.
func (t *BlockTally) Dir(path string) { t.dir(cleanTallyPath(path)) }

// File records a regular file of size bytes.
func (t *BlockTally) File(path string, size int64) {
	t.entry(cleanTallyPath(path))
	t.fileBytes += (max(size, 0) + ext4BlockBytes - 1) / ext4BlockBytes * ext4BlockBytes
}

// Symlink records a symlink to target.
func (t *BlockTally) Symlink(path, target string) {
	t.entry(cleanTallyPath(path))
	if len(target) > fastSymlinkMax {
		t.fileBytes += ext4BlockBytes
	}
}

// Other records an entry that takes an inode and no data blocks (a device,
// fifo or socket).
func (t *BlockTally) Other(path string) { t.entry(cleanTallyPath(path)) }

// Link records a hard link to a file already recorded: one more directory
// entry, and no inode or data blocks of its own.
func (t *BlockTally) Link(path string) {
	path = cleanTallyPath(path)
	dir, base := pathpkg.Split(path)
	t.dir(strings.TrimSuffix(dir, "/"))
	t.dirents[cleanTallyPath(dir)] += direntBytes(base)
}

// AllocatedBytes is the tree's files, long symlinks and directories in
// whole blocks.
func (t *BlockTally) AllocatedBytes() int64 {
	total := t.fileBytes
	for _, bytes := range t.dirents {
		total += dirBlocks(bytes) * ext4BlockBytes
	}
	return total
}

// dirBlocks is the blocks a directory of entry bytes takes. One block holds
// its entries linearly; a larger directory is an htree whose root block
// indexes leaves that run about three quarters full after splits. Past
// what the root can index, a second level of index blocks, themselves
// about three quarters full, sits between the root and the leaves.
func dirBlocks(bytes int64) int64 {
	if bytes <= ext4BlockBytes {
		return 1
	}
	const fill = 4 // of 3/4
	leaves := ceilDiv(bytes, ext4BlockBytes*3/fill)
	blocks := 1 + leaves
	if leaves > dxRootLimit {
		blocks += ceilDiv(leaves, dxNodeLimit*3/fill)
	}
	return blocks
}

func ceilDiv(n, d int64) int64 { return (n + d - 1) / d }

// Entries is the inodes the tree takes: every file, symlink, other entry
// and directory, the root included.
func (t *BlockTally) Entries() int64 { return t.entries }

func (t *BlockTally) entry(path string) {
	t.entries++
	t.Link(path)
}

func (t *BlockTally) dir(path string) {
	if t.dirents == nil {
		t.dirents = map[string]int64{}
	}
	path = cleanTallyPath(path)
	if _, ok := t.dirents[path]; ok {
		return
	}
	t.dirents[path] = emptyDirentBytes
	t.entries++
	if path == "." {
		return
	}
	parent, base := pathpkg.Split(path)
	parent = cleanTallyPath(parent)
	t.dir(parent)
	t.dirents[parent] += direntBytes(base)
}

func direntBytes(name string) int64 {
	return (direntHeaderBytes + int64(len(name)) + 3) &^ 3
}

func cleanTallyPath(path string) string {
	path = strings.Trim(pathpkg.Clean("/"+path), "/")
	if path == "" {
		return "."
	}
	return path
}

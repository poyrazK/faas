package ext4read

import (
	"context"
	"encoding/binary"
	"math"
)

// The jbd2 journal, big-endian. Only whole transactions count: one is
// committed once its commit block is there, which the guest writes after the
// rest of it reached the disk, and the image is a clone of one moment.

const (
	journalMagic = 0xC03B3998

	journalDescriptor = 1
	journalCommit     = 2
	journalSuperV2    = 4
	journalRevoke     = 5

	journalIncompatRevoke = 0x1
	journalIncompat64Bit  = 0x2
	journalIncompatAsync  = 0x4
	journalIncompatCsumV2 = 0x8
	journalIncompatCsumV3 = 0x10

	// maxJournalBlocks is the longest journal mke2fs makes by itself, 1 GiB,
	// and maxRevokes the most freed blocks read from one: a guest chooses
	// both, and what they describe is held in memory.
	maxJournalBlocks = 1 << 18
	maxRevokes       = 1 << 20

	tagEscaped  = 0x1
	tagSameUUID = 0x2
	tagLast     = 0x8
)

// journalCopy is a block's copy in the journal.
type journalCopy struct {
	block uint64
	// escaped: the block starts with the journal's magic, stored as zeros.
	escaped bool
}

type journal struct {
	fs          *FS
	inode       *inode
	blocks      uint32 // its length, and the first block of its log
	first       uint32
	incompat    uint32
	sequence    uint32
	start       uint32
	visited     uint32
	transaction [][]journalTag
	revoked     map[uint64]uint32
}

type journalTag struct {
	home uint64
	at   uint32
	flag uint32
}

// readJournal returns the committed blocks not yet written in place.
func (f *FS) readJournal(ctx context.Context) (map[uint64]journalCopy, error) {
	n, err := f.inode(ctx, f.sb.journalInode)
	if err != nil {
		return nil, err
	}
	j := &journal{fs: f, inode: n, revoked: map[uint64]uint32{}}
	if err := j.readSuper(ctx); err != nil {
		return nil, err
	}
	if j.start == 0 {
		return nil, nil
	}
	if j.blocks > maxJournalBlocks {
		return nil, unsupported("a journal of %d blocks", j.blocks)
	}
	if err := j.scan(ctx); err != nil {
		return nil, err
	}
	return j.replay(ctx)
}

func (j *journal) block(ctx context.Context, at uint32) ([]byte, error) {
	b := make([]byte, j.fs.sb.blockSize)
	return b, j.fs.readInode(ctx, j.inode, b, int64(at)*j.fs.sb.blockSize)
}

func (j *journal) readSuper(ctx context.Context) error {
	b, err := j.block(ctx, 0)
	if err != nil {
		return err
	}
	be := binary.BigEndian
	if be.Uint32(b) != journalMagic || be.Uint32(b[4:]) != journalSuperV2 {
		return corrupt("the journal has no superblock")
	}
	if int64(be.Uint32(b[0xC:])) != j.fs.sb.blockSize {
		return corrupt("the journal's block size")
	}
	j.blocks, j.first, j.sequence, j.start = be.Uint32(b[0x10:]), be.Uint32(b[0x14:]), be.Uint32(b[0x18:]), be.Uint32(b[0x1C:])
	j.incompat = be.Uint32(b[0x28:])
	if bad := j.incompat &^ (journalIncompatRevoke | journalIncompat64Bit | journalIncompatAsync | journalIncompatCsumV2 | journalIncompatCsumV3); bad != 0 {
		return unsupported("journal features %#x", bad)
	}
	if j.first == 0 || j.first >= j.blocks || int64(j.blocks) > j.inode.size/j.fs.sb.blockSize ||
		j.start != 0 && (j.start < j.first || j.start >= j.blocks) {
		return corrupt("the journal's bounds")
	}
	return nil
}

// next is the block n after at, wrapped.
func (j *journal) next(at, n uint32) uint32 {
	span := j.blocks - j.first
	return j.first + (at-j.first+n%span)%span
}

// scan walks the log and keeps each committed transaction's tags and
// revokes.
func (j *journal) scan(ctx context.Context) error {
	be := binary.BigEndian
	at, seq := j.start, j.sequence
	var tags []journalTag
	var revokes []uint64
	kept, revoked := 0, 0
	for j.visited < j.blocks {
		b, err := j.block(ctx, at)
		if err != nil {
			return err
		}
		if be.Uint32(b) != journalMagic || be.Uint32(b[8:]) != seq {
			return nil // the end of the log
		}
		used := uint32(1)
		switch be.Uint32(b[4:]) {
		case journalDescriptor:
			found, err := j.tags(b, at)
			if err != nil {
				return err
			}
			// Copies lie in the journal too, so a sound one has fewer.
			if kept += len(found); kept > maxJournalBlocks {
				return corrupt("the journal's tags")
			}
			tags = append(tags, found...)
			used += uint32(len(found)) //nolint:gosec // G115: a block's tags.
		case journalRevoke:
			found, err := j.revokes(b)
			if err != nil {
				return err
			}
			if revoked += len(found); revoked > maxRevokes {
				return unsupported("a journal of over %d revokes", maxRevokes)
			}
			revokes = append(revokes, found...)
		case journalCommit:
			j.transaction = append(j.transaction, tags)
			for _, r := range revokes {
				j.revoked[r] = seq
			}
			tags, revokes = nil, nil
			seq++
		default:
			return nil
		}
		j.visited += used
		at = j.next(at, used)
	}
	return nil
}

func (j *journal) tagSize() int {
	if j.incompat&journalIncompatCsumV3 != 0 {
		return 16
	}
	size := 8
	if j.incompat&journalIncompat64Bit != 0 {
		size += 4
	}
	if j.incompat&journalIncompatCsumV2 != 0 {
		size += 2
	}
	return size
}

func (j *journal) tailSize() int {
	if j.incompat&(journalIncompatCsumV2|journalIncompatCsumV3) != 0 {
		return 4
	}
	return 0
}

// tags lists the blocks a descriptor at block at describes; their copies
// follow it.
func (j *journal) tags(b []byte, at uint32) ([]journalTag, error) {
	be := binary.BigEndian
	size, end := j.tagSize(), len(b)-j.tailSize()
	var out []journalTag
	for p := 12; p+size <= end; {
		t := journalTag{home: uint64(be.Uint32(b[p:])), at: j.next(at, uint32(len(out))+1)} //nolint:gosec // G115: a block's tags.
		if j.incompat&journalIncompatCsumV3 != 0 {
			t.flag = be.Uint32(b[p+4:])
		} else {
			t.flag = uint32(be.Uint16(b[p+6:]))
		}
		if j.incompat&journalIncompat64Bit != 0 {
			t.home |= uint64(be.Uint32(b[p+8:])) << 32
		}
		if t.home >= j.fs.sb.blocks {
			// A filesystem grown online reaches past the old superblock's
			// end; readBytes checks against the newest one.
			if t.home > math.MaxInt64/uint64(j.fs.sb.blockSize) { //nolint:gosec // G115: a small positive.
				return nil, corrupt("a journal tag for block %d", t.home)
			}
		}
		out = append(out, t)
		p += size
		if t.flag&tagSameUUID == 0 {
			p += 16
		}
		if t.flag&tagLast != 0 {
			return out, nil
		}
	}
	return out, nil
}

func (j *journal) revokes(b []byte) ([]uint64, error) {
	be := binary.BigEndian
	used := int(be.Uint32(b[12:]))
	if used < 16 || used > len(b)-j.tailSize() {
		return nil, corrupt("a revoke block of %d bytes", used)
	}
	size := 4
	if j.incompat&journalIncompat64Bit != 0 {
		size = 8
	}
	var out []uint64
	for p := 16; p+size <= used; p += size {
		if size == 8 {
			out = append(out, be.Uint64(b[p:]))
		} else {
			out = append(out, uint64(be.Uint32(b[p:])))
		}
	}
	return out, nil
}

// replay maps each block to its newest committed copy. A block revoked in a
// later or the same transaction was freed: its copies count no more.
func (j *journal) replay(ctx context.Context) (map[uint64]journalCopy, error) {
	out := map[uint64]journalCopy{}
	for i, tags := range j.transaction {
		seq := j.sequence + uint32(i) //nolint:gosec // G115: at most the journal's blocks.
		for _, t := range tags {
			if last, ok := j.revoked[t.home]; ok && int32(last-seq) >= 0 { //nolint:gosec // G115: sequence numbers wrap.
				continue
			}
			r, err := j.fs.lookup(ctx, j.inode, uint64(t.at))
			if err != nil {
				return nil, err
			}
			if r.phys == 0 {
				return nil, corrupt("a hole in the journal")
			}
			out[t.home] = journalCopy{block: r.phys, escaped: t.flag&tagEscaped != 0}
		}
	}
	return out, nil
}

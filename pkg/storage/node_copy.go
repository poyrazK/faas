package storage

// adr: 20270101161500 — a live sandbox move copies the session's files
// straight from its node to the next one. A round after the first sends only
// the ranges that differ from the round before, found by comparing extent
// maps of two reflink clones, so nothing unchanged is read or sent.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
)

// NodeCopyChunkBytes bounds one chunk's data, well under gRPC's 4 MiB
// default message limit.
const NodeCopyChunkBytes = 1 << 20

// nodeCopyZeroBlock is the granularity at which zeros are sent as a length.
const nodeCopyZeroBlock = 64 << 10

// ErrNodeCopyCorrupt: the received file is not the one that was sent.
var ErrNodeCopyCorrupt = errors.New("storage: node copy does not match its source")

// NodeCopyChunk is one piece of a file: Data at Offset, or Zeros zero bytes
// there.
type NodeCopyChunk struct {
	Offset int64
	Data   []byte
	Zeros  int64
}

// NodeCopyEnd closes a copy: the file's size and the digest of every chunk.
type NodeCopyEnd struct {
	Size      int64
	SHA256    []byte
	DataBytes int64
}

// SendNodeCopy sends the file cur as chunks, in offset order. With base, a
// file the receiver holds too, it sends only the ranges that may differ.
func SendNodeCopy(ctx context.Context, base, cur string, send func(NodeCopyChunk) error) (NodeCopyEnd, error) {
	f, err := os.Open(cur) //nolint:forbidigo // a node-owned file the caller resolved.
	if err != nil {
		return NodeCopyEnd{}, fmt.Errorf("storage: node copy: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return NodeCopyEnd{}, fmt.Errorf("storage: node copy: %w", err)
	}
	ranges, err := nodeCopyRanges(base, cur, info.Size())
	if err != nil {
		return NodeCopyEnd{}, err
	}
	end := NodeCopyEnd{Size: info.Size()}
	sum := sha256.New()
	emit := func(c NodeCopyChunk) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		digestNodeCopyChunk(sum, c)
		end.DataBytes += int64(len(c.Data))
		return send(c)
	}
	for _, r := range ranges {
		if err := sendNodeCopyRange(f, r, emit); err != nil {
			return NodeCopyEnd{}, fmt.Errorf("storage: node copy %s: %w", filepath.Base(cur), err)
		}
	}
	end.SHA256 = sum.Sum(nil)
	return end, nil
}

// nodeCopyRanges are the ranges of cur to send, clipped to its size: the
// whole file where the platform or filesystem maps no extents.
func nodeCopyRanges(base, cur string, size int64) ([]Range, error) {
	var ranges []Range
	var err error
	if base == "" {
		ranges, err = DataRanges(cur)
	} else {
		ranges, err = ChangedRanges(base, cur)
	}
	if errors.Is(err, ErrExtentsUnsupported) {
		ranges, err = []Range{{Start: 0, End: size}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: node copy: compare: %w", err)
	}
	out := ranges[:0]
	for _, r := range ranges {
		if r.End = min(r.End, size); r.Start < r.End {
			out = append(out, r)
		}
	}
	return out, nil
}

// sendNodeCopyRange sends r of f, runs of zero blocks as their length.
func sendNodeCopyRange(f io.ReaderAt, r Range, emit func(NodeCopyChunk) error) error {
	buf := make([]byte, NodeCopyChunkBytes)
	zeroAt, zeros := int64(0), int64(0)
	flushZeros := func() error {
		if zeros == 0 {
			return nil
		}
		c := NodeCopyChunk{Offset: zeroAt, Zeros: zeros}
		zeros = 0
		return emit(c)
	}
	for off := r.Start; off < r.End; {
		n := min(int64(len(buf)), r.End-off)
		if _, err := f.ReadAt(buf[:n], off); err != nil {
			return err
		}
		for at := int64(0); at < n; {
			zero := isZero(buf[at:min(at+nodeCopyZeroBlock, n)])
			stop := min(at+nodeCopyZeroBlock, n)
			for stop < n && isZero(buf[stop:min(stop+nodeCopyZeroBlock, n)]) == zero {
				stop = min(stop+nodeCopyZeroBlock, n)
			}
			if zero {
				if zeros == 0 {
					zeroAt = off + at
				}
				zeros += stop - at
			} else {
				if err := flushZeros(); err != nil {
					return err
				}
				if err := emit(NodeCopyChunk{Offset: off + at, Data: buf[at:stop]}); err != nil {
					return err
				}
			}
			at = stop
		}
		off += n
	}
	return flushZeros()
}

var nodeCopyZeros [nodeCopyZeroBlock]byte

func isZero(b []byte) bool { return bytes.Equal(b, nodeCopyZeros[:len(b)]) }

func digestNodeCopyChunk(h hash.Hash, c NodeCopyChunk) {
	var head [24]byte
	binary.BigEndian.PutUint64(head[0:], uint64(c.Offset))
	binary.BigEndian.PutUint64(head[8:], uint64(len(c.Data)))
	binary.BigEndian.PutUint64(head[16:], uint64(c.Zeros))
	_, _ = h.Write(head[:])
	_, _ = h.Write(c.Data)
}

// NodeCopyWriter builds a received file beside dst and puts it in place once
// it is whole.
type NodeCopyWriter struct {
	dst  string
	f    *os.File
	sum  hash.Hash
	next int64
	base bool
}

// NewNodeCopyWriter starts dst from base, a file this node holds, or from
// nothing. Only one writer may build a dst at a time.
func NewNodeCopyWriter(dst, base string) (*NodeCopyWriter, error) {
	tmp := dst + ".receiving"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("storage: node copy: %w", err)
	}
	if base != "" {
		if _, err := CloneFile(tmp, base); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE, 0o600) //nolint:forbidigo // a node-owned path the caller resolved.
	if err != nil {
		return nil, fmt.Errorf("storage: node copy: %w", err)
	}
	return &NodeCopyWriter{dst: dst, f: f, sum: sha256.New(), base: base != ""}, nil
}

// Write applies one chunk. Chunks come in offset order, never overlapping.
func (w *NodeCopyWriter) Write(c NodeCopyChunk) error {
	n := int64(len(c.Data))
	if c.Zeros > 0 {
		n = c.Zeros
	}
	if c.Offset < w.next || n <= 0 || c.Zeros < 0 || c.Zeros > 0 && len(c.Data) > 0 || c.Offset+n < c.Offset {
		return fmt.Errorf("%w: chunk out of order", ErrNodeCopyCorrupt)
	}
	w.next = c.Offset + n
	digestNodeCopyChunk(w.sum, c)
	if c.Zeros == 0 {
		_, err := w.f.WriteAt(c.Data, c.Offset)
		return err
	}
	if !w.base {
		return nil // a new file reads zeros there already
	}
	for off, left := c.Offset, c.Zeros; left > 0; {
		k := min(left, nodeCopyZeroBlock)
		if _, err := w.f.WriteAt(nodeCopyZeros[:k], off); err != nil {
			return err
		}
		off, left = off+k, left-k
	}
	return nil
}

// Finish checks the copy against end, makes it durable and puts it at dst.
// The writer is spent either way.
func (w *NodeCopyWriter) Finish(end NodeCopyEnd) (err error) {
	defer func() {
		if err != nil {
			w.Abort()
		}
	}()
	if w.next > end.Size || !bytes.Equal(w.sum.Sum(nil), end.SHA256) {
		return ErrNodeCopyCorrupt
	}
	if err := w.f.Truncate(end.Size); err != nil {
		return fmt.Errorf("storage: node copy: size: %w", err)
	}
	if err := w.f.Sync(); err != nil {
		return fmt.Errorf("storage: node copy: sync: %w", err)
	}
	if err := w.f.Close(); err != nil {
		return fmt.Errorf("storage: node copy: close: %w", err)
	}
	if err := os.Rename(w.dst+".receiving", w.dst); err != nil {
		return fmt.Errorf("storage: node copy: place: %w", err)
	}
	return nil
}

// Abort drops an unfinished copy; dst is left as it was.
func (w *NodeCopyWriter) Abort() {
	_ = w.f.Close()
	_ = os.Remove(w.dst + ".receiving")
}

package wsync

// The apply stream: a push's ops as one gzip tar. Each entry carries PAX
// records saying what to do and what it expects:
//
//	GREGALE.sync.op    "put" or "delete"
//	GREGALE.sync.base  the remote version the op replaces (Absent: none);
//	                   no record forces the op over whatever is there
//	GREGALE.sync.hash  a put file's content SHA-256, which the receiver checks
//
// A put file is a regular entry with its bytes and mode, a put link a
// symlink entry, and a delete a zero-length regular entry. "mkdir" and
// "rmdir", for a receiver that lists directories (TypeDir), are directory
// entries without a base.

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
)

// PAX record keys of the apply stream.
const (
	paxOp   = "GREGALE.sync.op"
	paxBase = "GREGALE.sync.base"
	paxHash = "GREGALE.sync.hash"
	// paxChunked marks a put file sent as chunks: the entry's body is the
	// chunk list ("hash size" per line) and paxSize the file's size.
	paxChunked = "GREGALE.sync.chunked"
	paxSize    = "GREGALE.sync.size"
)

// WriteStream writes ops as an apply stream, reading put files and links
// from root (the local sync root). force leaves out every base, so the
// receiver applies each op whatever the remote holds. A file that changed
// since it was scanned fails the stream: its hash would not match.
func WriteStream(w io.Writer, root *os.Root, ops []Op, force bool) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	for _, op := range ops {
		if err := writeOp(tw, root, op.Path, op, force); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

// writeOp writes op, reading a put's file or link at name inside root.
func writeOp(tw *tar.Writer, root *os.Root, name string, op Op, force bool) error {
	hdr := &tar.Header{Name: op.Path, Format: tar.FormatPAX, PAXRecords: map[string]string{paxOp: op.Kind},
		Typeflag: tar.TypeReg, Mode: 0o644}
	if op.isDir() {
		hdr.Typeflag, hdr.Mode = tar.TypeDir, 0o755
		return tw.WriteHeader(hdr)
	}
	if !force {
		hdr.PAXRecords[paxBase] = op.Base
	}
	if op.Kind == OpDelete {
		return tw.WriteHeader(hdr)
	}
	switch op.Entry.Type {
	case TypeSymlink:
		target, err := root.Readlink(name)
		if err != nil {
			return fmt.Errorf("read link %s: %w", op.Path, err)
		}
		if HashLink(target) != op.Entry.Hash {
			return fmt.Errorf("%s changed while syncing; run the sync again", op.Path)
		}
		hdr.Typeflag, hdr.Linkname, hdr.Mode = tar.TypeSymlink, target, 0o777
		return tw.WriteHeader(hdr)
	case TypeFile:
		f, err := root.Open(name)
		if err != nil {
			return fmt.Errorf("open %s: %w", op.Path, err)
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != op.Entry.Size {
			return fmt.Errorf("%s changed while syncing; run the sync again", op.Path)
		}
		hdr.Size, hdr.Mode = info.Size(), int64(op.Entry.Mode&0o777)
		hdr.PAXRecords[paxHash] = op.Entry.Hash
		if len(op.Chunks) > 0 {
			list := encodeChunkList(op.Chunks)
			hdr.PAXRecords[paxChunked] = "1"
			hdr.PAXRecords[paxSize] = strconv.FormatInt(info.Size(), 10)
			hdr.Size = int64(len(list))
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			_, err := tw.Write(list)
			return err
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := io.CopyN(tw, f, hdr.Size); err != nil {
			return fmt.Errorf("send %s: %w", op.Path, err)
		}
		return nil
	}
	return fmt.Errorf("%s: unknown entry type %q", op.Path, op.Entry.Type)
}

// StreamOp is one op read from an apply stream.
type StreamOp struct {
	Kind string
	Path string
	// Type is TypeFile or TypeSymlink for a put.
	Type string
	Mode fs.FileMode
	Size int64
	// Hash is a put file's declared content hash.
	Hash string
	// Target is a put link's target.
	Target string
	// Base is the expected remote version; Force means none was given.
	Base  string
	Force bool
	// Chunks list a chunked put file's chunks, which the receiver finds
	// itself (ApplyOptions.Chunks); its entry carries no contents.
	Chunks []ChunkRef
}

func (op Op) isDir() bool       { return op.Kind == OpMakeDir || op.Kind == OpRemoveDir }
func (op StreamOp) isDir() bool { return Op{Kind: op.Kind}.isDir() }

// Version is the version the op leaves at its path; a directory op leaves
// one that no entry has.
func (op StreamOp) Version() string {
	if op.isDir() {
		return op.Kind
	}
	if op.Kind == OpDelete {
		return Absent
	}
	e := Entry{Type: op.Type, Mode: uint32(op.Mode), Hash: op.Hash}
	if op.Type == TypeSymlink {
		e.Hash = HashLink(op.Target)
	}
	return e.Version()
}

// StreamReader reads an apply stream.
type StreamReader struct {
	gz *gzip.Reader
	tr *tar.Reader
}

// ErrBadStream is an apply stream that is not one.
var ErrBadStream = errors.New("wsync: not a valid sync stream")

// NewStreamReader starts reading an apply stream.
func NewStreamReader(r io.Reader) (*StreamReader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: not gzip", ErrBadStream)
	}
	return &StreamReader{gz: gz, tr: tar.NewReader(gz)}, nil
}

// Next returns the next op and, for a put file, a reader of its contents
// valid until the following call. It returns io.EOF at the end.
func (s *StreamReader) Next() (StreamOp, io.Reader, error) {
	for {
		hdr, err := s.tr.Next()
		if errors.Is(err, io.EOF) {
			return StreamOp{}, nil, io.EOF
		}
		if err != nil {
			return StreamOp{}, nil, fmt.Errorf("%w: %w", ErrBadStream, err)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		op, err := parseStreamOp(hdr)
		if err != nil {
			return StreamOp{}, nil, err
		}
		if hdr.PAXRecords[paxChunked] == "1" && op.Kind == OpPut && op.Type == TypeFile {
			size, err := strconv.ParseInt(hdr.PAXRecords[paxSize], 10, 64)
			if err != nil || size < 0 || hdr.Size > size/ChunkMin*80+80 {
				return StreamOp{}, nil, fmt.Errorf("%w: %s: a bad chunk list", ErrBadStream, op.Path)
			}
			list, err := io.ReadAll(io.LimitReader(s.tr, hdr.Size))
			if err != nil {
				return StreamOp{}, nil, fmt.Errorf("%w: %w", ErrBadStream, err)
			}
			if op.Chunks, err = decodeChunkList(list, size); err != nil {
				return StreamOp{}, nil, err
			}
			op.Size = size
			return op, nil, nil
		}
		if op.Kind == OpPut && op.Type == TypeFile {
			return op, s.tr, nil
		}
		return op, nil, nil
	}
}

func parseStreamOp(hdr *tar.Header) (StreamOp, error) {
	bad := func(format string, args ...any) (StreamOp, error) {
		return StreamOp{}, fmt.Errorf("%w: %s", ErrBadStream, fmt.Sprintf(format, args...))
	}
	name := strings.TrimPrefix(hdr.Name, "./")
	if hdr.Typeflag == tar.TypeDir {
		name = strings.TrimSuffix(name, "/")
	}
	if !ValidPath(name) {
		return bad("entry %q leaves the sync root", hdr.Name)
	}
	op := StreamOp{Kind: hdr.PAXRecords[paxOp], Path: name}
	base, hasBase := hdr.PAXRecords[paxBase]
	op.Base, op.Force = base, !hasBase
	if hasBase && !ValidVersion(base) {
		return bad("%s: base %q is not a version", name, base)
	}
	switch op.Kind {
	case OpMakeDir, OpRemoveDir:
		if hdr.Typeflag != tar.TypeDir || hasBase {
			return bad("%s: %s names a directory, without a base", name, op.Kind)
		}
		op.Force = false // it never expects a version
	case OpDelete:
		if hdr.Typeflag != tar.TypeReg || hdr.Size != 0 {
			return bad("%s: a delete carries no contents", name)
		}
	case OpPut:
		switch hdr.Typeflag {
		case tar.TypeReg:
			op.Type, op.Size, op.Mode = TypeFile, hdr.Size, fs.FileMode(hdr.Mode).Perm()
			op.Hash = hdr.PAXRecords[paxHash]
			if !ValidHash(op.Hash) || op.Size < 0 {
				return bad("%s: a file needs its content hash", name)
			}
		case tar.TypeSymlink:
			op.Type, op.Target = TypeSymlink, hdr.Linkname
			if op.Target == "" || strings.ContainsRune(op.Target, 0) || len(op.Target) > 4096 {
				return bad("%s: a link needs a target", name)
			}
		default:
			return bad("%s: only files and links are synced", name)
		}
	default:
		return bad("%s: unknown op %q", name, op.Kind)
	}
	return op, nil
}

// Close releases the reader.
func (s *StreamReader) Close() error { return s.gz.Close() }

// FetchOptions configure WriteFetchStream.
type FetchOptions struct {
	// Index, when set, sends each file of ChunkThreshold bytes or more as
	// a chunk list, indexing its chunks so the client can ask for those it
	// lacks.
	Index *ChunkIndex
	// Reserved is a top-level name of dir that is never read.
	Reserved string
	Cache    Cache
	// MaxBytes bounds the files' total size.
	MaxBytes int64
}

// WriteFetchStream writes the current contents of paths (relative to dir
// inside root) as an apply stream without bases: a file or link as a put, a
// path that does not exist as a delete. It reads nothing through a
// symlinked directory. A path that is now a directory or a special file
// fails the stream: the tree changed since its manifest was read.
func WriteFetchStream(w io.Writer, root *os.Root, dir string, paths []string, opts FetchOptions) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	var total int64
	for _, p := range paths {
		if !ValidPath(p) {
			return applyErr(ApplyCodeInvalid, "%q is not a path inside the sync root", p)
		}
		if opts.Reserved != "" && (p == opts.Reserved || strings.HasPrefix(p, opts.Reserved+"/")) {
			return applyErr(ApplyCodeOutside, "%s is reserved for the image's template state", p)
		}
		name := path.Join(dir, p)
		if err := refuseLinks(root, path.Dir(name)); err != nil {
			return err
		}
		cur, err := currentEntry(root, name, opts.Cache)
		if err != nil {
			return err
		}
		op := Op{Kind: OpDelete, Path: p}
		if cur != nil {
			if cur.Type != TypeFile && cur.Type != TypeSymlink {
				return applyErr(ApplyCodeNotADir, "%s is no longer a file; run the sync again", p)
			}
			total += cur.Size
			if total > opts.MaxBytes {
				return applyErr(ApplyCodeTooLarge, "the files to fetch are over %d bytes", opts.MaxBytes)
			}
			cur.Path = p
			op.Kind, op.Entry = OpPut, *cur
			if opts.Index != nil && cur.Type == TypeFile && cur.Size >= ChunkThreshold {
				if op.Chunks, err = opts.Index.AddFile(root, name); err != nil {
					return applyErr(ApplyCodeFilesystem, "read %s: %v", p, err)
				}
			}
		}
		if err := writeOp(tw, root, name, op, true); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

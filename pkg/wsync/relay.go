package wsync

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// ErrChanged is a file that is no longer the version a plan saw.
var ErrChanged = errors.New("it changed while syncing; run the sync again")

// Relay writes ops as an apply stream, taking the files and links they put
// from fetched, another sandbox's fetch stream (WriteFetchStream, without
// chunk lists), so that nothing is kept between the two
// (ADR-20261218140941 amendment 16). Each file must be the version its op
// names; the receiver checks its contents against that. A file in made is not
// fetched: its contents are there; nor is one whose op lists chunks, which the
// receiver has by now. Each small file that passes goes to seen,
// when it is set.
func Relay(w io.Writer, fetched io.Reader, ops []Op, made map[string][]byte, seen func(hash string, data []byte)) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	want := map[string]Op{}
	for _, op := range ops {
		if _, ok := made[op.Path]; op.Kind == OpPut && !ok && len(op.Chunks) == 0 {
			want[op.Path] = op
		}
	}
	if len(want) > 0 {
		if err := relayPuts(tw, fetched, want, seen); err != nil {
			return err
		}
	}
	for _, op := range ops {
		if op.Kind != OpPut {
			if err := writeOp(tw, nil, "", op, false); err != nil {
				return err
			}
			continue
		}
		if len(op.Chunks) > 0 {
			list := encodeChunkList(op.Chunks)
			hdr := relayHeader(op, op.Entry.Mode, int64(len(list)))
			hdr.PAXRecords[paxChunked], hdr.PAXRecords[paxSize] = "1", strconv.FormatInt(op.Entry.Size, 10)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if _, err := tw.Write(list); err != nil {
				return fmt.Errorf("send %s: %w", op.Path, err)
			}
			continue
		}
		if data, ok := made[op.Path]; ok {
			hdr := relayHeader(op, op.Entry.Mode, int64(len(data)))
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if _, err := tw.Write(data); err != nil {
				return fmt.Errorf("send %s: %w", op.Path, err)
			}
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

// relayHeader is a file's header in an apply stream.
func relayHeader(op Op, mode uint32, size int64) *tar.Header {
	return &tar.Header{Name: op.Path, Format: tar.FormatPAX, Typeflag: tar.TypeReg, Mode: int64(mode & 0o777), Size: size,
		PAXRecords: map[string]string{paxOp: OpPut, paxBase: op.Base, paxHash: op.Entry.Hash}}
}

func relayPuts(tw *tar.Writer, fetched io.Reader, want map[string]Op, seen func(hash string, data []byte)) error {
	in, err := NewStreamReader(fetched)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	for {
		got, body, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		op, asked := want[got.Path]
		if !asked || got.Chunks != nil {
			return fmt.Errorf("%w: %s was not asked for", ErrBadStream, got.Path)
		}
		if got.Version() != op.Entry.Version() {
			return fmt.Errorf("%s: %w", got.Path, ErrChanged)
		}
		delete(want, got.Path)
		hdr := &tar.Header{Name: got.Path, Format: tar.FormatPAX, PAXRecords: map[string]string{paxOp: OpPut, paxBase: op.Base},
			Typeflag: tar.TypeSymlink, Linkname: got.Target, Mode: 0o777}
		if got.Type == TypeFile {
			hdr = relayHeader(op, uint32(got.Mode.Perm()), got.Size)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if body == nil {
			continue
		}
		var kept bytes.Buffer
		if seen != nil && Mergeable(&op.Entry) {
			body = io.TeeReader(body, &kept)
		}
		if _, err := io.Copy(tw, body); err != nil {
			return fmt.Errorf("send %s: %w", got.Path, err)
		}
		if kept.Len() > 0 && hashBytes(kept.Bytes()) == got.Hash {
			seen(got.Hash, kept.Bytes())
		}
	}
	for p := range want {
		return fmt.Errorf("%s: %w", p, ErrChanged)
	}
	return nil
}

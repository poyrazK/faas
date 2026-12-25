package wsync

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// ErrChanged is a file that is no longer the version a plan saw.
var ErrChanged = errors.New("it changed while syncing; run the sync again")

// Relay writes ops as an apply stream, taking the files and links they put
// from fetched, another sandbox's fetch stream (WriteFetchStream, without
// chunk lists), so that nothing is kept between the two
// (ADR-20261218140941 amendment 16). Each file must be the version its op
// names; the receiver checks its contents against that.
func Relay(w io.Writer, fetched io.Reader, ops []Op) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	want := map[string]Op{}
	for _, op := range ops {
		if op.Kind == OpPut {
			want[op.Path] = op
		}
	}
	if len(want) > 0 {
		if err := relayPuts(tw, fetched, want); err != nil {
			return err
		}
	}
	for _, op := range ops {
		if op.Kind != OpPut {
			if err := writeOp(tw, nil, "", op, false); err != nil {
				return err
			}
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

func relayPuts(tw *tar.Writer, fetched io.Reader, want map[string]Op) error {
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
			hdr.Typeflag, hdr.Linkname, hdr.Mode, hdr.Size = tar.TypeReg, "", int64(got.Mode), got.Size
			hdr.PAXRecords[paxHash] = got.Hash
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if body != nil {
			if _, err := io.Copy(tw, body); err != nil {
				return fmt.Errorf("send %s: %w", got.Path, err)
			}
		}
	}
	for p := range want {
		return fmt.Errorf("%s: %w", p, ErrChanged)
	}
	return nil
}

package workspacearchive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
)

// ReadVerified checks the compressed size and SHA-256 while read consumes the
// archive. Callers must wait for verification to succeed before publishing
// anything read from the stream.
func ReadVerified(r io.Reader, size int64, checksum string, read func(io.Reader) error) error {
	expected, err := hex.DecodeString(checksum)
	if err != nil || len(expected) != sha256.Size || size <= 0 || size == math.MaxInt64 {
		return errors.New("invalid workspace archive size or checksum")
	}
	digest := sha256.New()
	limited := &io.LimitedReader{R: r, N: size + 1}
	if err := read(io.TeeReader(limited, digest)); err != nil {
		return err
	}
	if limited.N != 1 || !bytes.Equal(expected, digest.Sum(nil)) {
		return errors.New("workspace archive did not match the expected size and checksum")
	}
	return nil
}

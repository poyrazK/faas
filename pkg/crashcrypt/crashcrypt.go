// Package crashcrypt encrypts ADR-733 crash captures. A capture's objects
// (memory, vmstate, private drive, backing identity) are compressed and
// age-encrypted to a fresh per-capture identity; that identity is sealed to
// the fleet recipient and stored on the capture row. The encrypted twin of
// object key is key + Suffix.
//
// imaged encrypts captures already on local storage (plaintext_state
// present → absent). On a remote backend vmmd encrypts at capture time
// through Backend, so plaintext never reaches the shared store or a node's
// read-through cache, and decrypts at fork restore into its own staging.
package crashcrypt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Suffix names an object's encrypted twin.
const Suffix = ".age"

// sealedKeyMax bounds the sealed identity (an age X25519 identity string).
const sealedKeyMax = 256

// Namespace binds a sealed key to its capture.
func Namespace(captureID string) string { return "crash_capture:" + captureID }

// NewKey generates a capture identity and seals it to recipient.
func NewKey(recipient *agekey.Recipient, captureID string) (*agekey.Identity, []byte, error) {
	return NewKeyTo([]*agekey.Recipient{recipient}, captureID)
}

// NewKeyTo is NewKey for a domain that seals to more than one recipient.
func NewKeyTo(recipients []*agekey.Recipient, captureID string) (*agekey.Identity, []byte, error) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		return nil, nil, fmt.Errorf("crashcrypt: generate capture key: %w", err)
	}
	sealed, err := secretbox.SealBytesTo(recipients, Namespace(captureID), []byte(identity.String()), sealedKeyMax)
	if err != nil {
		return nil, nil, fmt.Errorf("crashcrypt: seal capture key: %w", err)
	}
	return identity, sealed, nil
}

// OpenKey opens a sealed capture identity with any of identities and checks
// it belongs to captureID.
func OpenKey(identities []*agekey.Identity, captureID string, sealed []byte) (*agekey.Identity, error) {
	if len(identities) == 0 || len(sealed) == 0 {
		return nil, errors.New("crashcrypt: no key to open the capture")
	}
	namespace, raw, err := secretbox.OpenBytesMulti(identities, sealed)
	if err != nil {
		return nil, fmt.Errorf("crashcrypt: open sealed key: %w", err)
	}
	if namespace != Namespace(captureID) {
		return nil, errors.New("crashcrypt: sealed key belongs to another capture")
	}
	identity, err := agekey.ParseIdentity(string(raw))
	if err != nil {
		return nil, fmt.Errorf("crashcrypt: parse capture key: %w", err)
	}
	return identity, nil
}

// Encrypt writes src to dst compressed and encrypted to recipient.
func Encrypt(dst io.Writer, src io.Reader, recipient age.Recipient) error {
	aw, err := age.Encrypt(dst, recipient)
	if err != nil {
		return err
	}
	zw, err := zstd.NewWriter(aw, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, src); err != nil {
		_ = zw.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return aw.Close()
}

// Decrypt returns a reader of src's plaintext, in either format (Encrypt's
// age stream or EncryptChunked's v2).
func Decrypt(src io.Reader, identity age.Identity) (io.ReadCloser, error) {
	return openStream(src, identity)
}

// Backend stores one capture's objects encrypted in Inner: Put writes only
// the encrypted twin, Get decrypts it, Delete removes both forms. It does not
// implement storage.LocalPathResolver, so no caller can publish or read a
// capture object through a local path that bypasses encryption.
type Backend struct {
	Inner    storage.StorageBackend
	Identity *agekey.Identity
	// Chunked writes the v2 format (EncryptChunked), which a wake opens in
	// parallel without touching zero pages. Readers take both formats; turn
	// it on only once every vmmd that may restore the object reads v2.
	Chunked bool
}

var _ storage.StorageBackend = Backend{}

func (b Backend) Put(ctx context.Context, key string, r io.Reader) error {
	encrypt := Encrypt
	if b.Chunked {
		encrypt = EncryptChunked
	}
	return put(ctx, b.Inner, key, r, func(w io.Writer, r io.Reader) error { return encrypt(w, r, b.Identity.Recipient()) })
}

func put(ctx context.Context, inner storage.StorageBackend, key string, r io.Reader, encrypt func(io.Writer, io.Reader) error) error {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := encrypt(pw, r)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	putErr := inner.Put(ctx, key+Suffix, pr)
	_ = pr.CloseWithError(errors.New("crashcrypt: put finished"))
	encErr := <-done
	if putErr != nil {
		return putErr
	}
	return encErr
}

func (b Backend) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	src, err := b.Inner.Get(ctx, key+Suffix)
	if err != nil {
		return nil, err
	}
	plain, err := Decrypt(src, b.Identity)
	if err != nil {
		_ = src.Close()
		return nil, fmt.Errorf("crashcrypt: decrypt %s: %w", key, err)
	}
	return readClosers{Reader: plain, closers: []io.Closer{plain, src}}, nil
}

// MaterializeTo decrypts key's plaintext into dst in parallel, leaving zero
// chunks as holes (DecryptToFile).
func (b Backend) MaterializeTo(ctx context.Context, key string, dst *os.File) (int64, error) {
	src, err := b.Inner.Get(ctx, key+Suffix)
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	n, err := DecryptToFile(ctx, dst, src, b.Identity)
	if err != nil {
		return 0, fmt.Errorf("crashcrypt: decrypt %s: %w", key, err)
	}
	return n, nil
}

func (b Backend) Delete(ctx context.Context, key string) error {
	return errors.Join(ignoreNotFound(b.Inner.Delete(ctx, key+Suffix)), ignoreNotFound(b.Inner.Delete(ctx, key)))
}

// ErrWriteOnly: a Sealer holds only the public key.
var ErrWriteOnly = errors.New("crashcrypt: this store encrypts to a public key and cannot read")

// Sealer is Backend for a writer that must not read back what it wrote: it
// holds only the recipient. Backend with the recipient's identity reads it.
type Sealer struct {
	Inner     storage.StorageBackend
	Recipient *agekey.Recipient
}

var _ storage.StorageBackend = Sealer{}

func (s Sealer) Put(ctx context.Context, key string, r io.Reader) error {
	return put(ctx, s.Inner, key, r, func(w io.Writer, r io.Reader) error { return Encrypt(w, r, s.Recipient) })
}

func (Sealer) Get(context.Context, string) (io.ReadCloser, error) { return nil, ErrWriteOnly }

func (s Sealer) Delete(ctx context.Context, key string) error {
	return Backend{Inner: s.Inner}.Delete(ctx, key)
}

func ignoreNotFound(err error) error {
	if storage.IsNotFound(err) {
		return nil
	}
	return err
}

type readClosers struct {
	io.Reader
	closers []io.Closer
}

func (r readClosers) Close() error {
	var errs []error
	for _, c := range r.closers {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}

// sparseBlock is the granularity CopySparse checks for zero blocks.
const sparseBlock = 64 << 10

// CopySparse copies src into dst (positioned at 0), seeking over all-zero
// blocks instead of writing them, and sets dst's length to the bytes copied.
// A decrypted capture would otherwise be written dense: guest memory and a
// private drive are mostly zero, and the original files were sparse.
func CopySparse(dst *os.File, src io.Reader) (int64, error) {
	buf := make([]byte, sparseBlock)
	var written int64
	for {
		n, err := io.ReadFull(src, buf)
		if n > 0 {
			if isZero(buf[:n]) {
				if _, serr := dst.Seek(int64(n), io.SeekCurrent); serr != nil {
					return written, serr
				}
			} else if _, werr := dst.Write(buf[:n]); werr != nil {
				return written, werr
			}
			written += int64(n)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return written, dst.Truncate(written)
		}
		if err != nil {
			return written, err
		}
	}
}

// zeroBlock is compared against with bytes.Equal, which is vectorized; a
// byte loop dominated a mostly-zero memory image's open time.
var zeroBlock = make([]byte, sparseBlock)

func isZero(b []byte) bool {
	for len(b) > 0 {
		n := min(len(b), len(zeroBlock))
		if !bytes.Equal(b[:n], zeroBlock[:n]) {
			return false
		}
		b = b[n:]
	}
	return true
}

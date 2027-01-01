package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// A run that started from a commit saves only what changed since
// (ADR-20261224211500 amendment 3), so a large repository costs its checkpoints
// and its workspace nothing. The commit's archive is already stored, as the
// input image the run got. agentd puts it in front of those changes again
// when it makes the input image of the run that goes on from them.

var (
	errNoCheckout    = errors.New("the archive holds only changes to a checkout this agentd does not know")
	errCheckoutGone  = errors.New("the commit its changes start from is missing or damaged")
	errImageTooLarge = errors.New("its files do not fit the input drive")
)

// saveSinceCheckout asks the guest to save only what changed since the commit
// the run started from, and returns that commit's archive. Nothing deletes
// the archives of commits (markCommit); a dev run's or a customer's own files expire, so a
// run that got those saves everything.
func saveSinceCheckout(claim agentstore.Claim, req *agentrunproto.Request) *agentstore.CheckoutArchive {
	var from *agentstore.CheckoutArchive
	switch {
	case claim.Continue != nil:
		from = claim.Continue.Checkout
	case claim.Checkout != nil && claim.Source == nil && req.Checkout != nil:
		from = &agentstore.CheckoutArchive{SHA256: req.Checkout.SHA256, Bytes: req.Checkout.Bytes}
	}
	if from == nil || req.KeepWorkspace == nil {
		return nil
	}
	left := agentrunproto.InputDriveBytes - agentrunproto.InputHeaderBytes - from.Bytes // both are on the next run's drive
	if left < 1 {
		return nil
	}
	if req.Env == nil {
		req.Env = map[string]string{}
	}
	req.Env[agentrunproto.SinceCheckoutEnv] = "1"
	req.KeepWorkspace.MaxBytes = min(req.KeepWorkspace.MaxBytes, left)
	if req.Checkpoints != nil {
		req.Checkpoints.MaxBytes = min(req.Checkpoints.MaxBytes, left)
	}
	return from
}

// imageSpool collects the archives of one input image.
type imageSpool struct {
	file *os.File
	hash hash.Hash
	size int64
}

// spoolImage starts an input image with a commit's archive, or empty when
// checkout is nil. The caller drops its file.
func (w *Workspaces) spoolImage(ctx context.Context, accountID string, checkout *agentstore.CheckoutArchive) (*imageSpool, error) {
	file, err := os.CreateTemp(w.TempDir, "agent-image-*")
	if err != nil {
		return nil, fmt.Errorf("spool the input image: %w", err)
	}
	s := &imageSpool{file: file, hash: sha256.New()}
	if checkout == nil {
		return s, nil
	}
	if err := w.fetchCheckout(ctx, s, accountID, *checkout); err != nil {
		dropFile(file)
		return nil, err
	}
	return s, nil
}

func (s *imageSpool) Write(p []byte) (int, error) {
	n, err := s.file.Write(p)
	_, _ = s.hash.Write(p[:n])
	s.size += int64(n)
	return n, err
}

// finish makes the file ready to read, and returns the digest of what it holds.
func (s *imageSpool) finish() (sum [sha256.Size]byte, err error) {
	if s.size > agentrunproto.InputDriveBytes-agentrunproto.InputHeaderBytes {
		return sum, errImageTooLarge
	}
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return sum, fmt.Errorf("read the input image back: %w", err)
	}
	return [sha256.Size]byte(s.hash.Sum(nil)), nil
}

// fetchCheckout copies a commit's archive out of its input image.
func (w *Workspaces) fetchCheckout(ctx context.Context, to io.Writer, accountID string, checkout agentstore.CheckoutArchive) error {
	object, err := w.Storage.Get(ctx, agentrunproto.InputImageKey(accountID, checkout.SHA256))
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return errCheckoutGone
	}
	if err != nil {
		return fmt.Errorf("read the checkout: %w", err)
	}
	defer func() { _ = object.Close() }()
	sum := sha256.New()
	_, err = io.CopyN(io.Discard, object, agentrunproto.InputHeaderBytes)
	if err == nil {
		_, err = io.CopyN(io.MultiWriter(to, sum), object, checkout.Bytes)
	}
	if errors.Is(err, io.EOF) || err == nil && hex.EncodeToString(sum.Sum(nil)) != checkout.SHA256 {
		return errCheckoutGone
	}
	if err != nil {
		return fmt.Errorf("read the checkout: %w", err)
	}
	return nil
}

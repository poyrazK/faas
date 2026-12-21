package objectnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Progress and findings are independent of object publication. Old worklist
// targets are revalidated after ordinary startup garbage collection.
//
//nolint:contextcheck // The context-free Open API validates the checkpoint before releasing startup control.
func (s *Store) recoverScrub() error {
	return s.recoverScrubContext(context.Background())
}

func (s *Store) recoverScrubContext(ctx context.Context) error {
	if err := os.Mkdir(s.scrubPath("findings"), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := syncDirectory(s.scrubPath("")); err != nil {
		return err
	}
	p, err := s.readScrubState()
	if err != nil {
		return err
	}
	if err := s.verifyRunningScrubWorklist(ctx, p); err != nil {
		return err
	}
	if err = visitDirectory(s.scrubPath("findings"), func(e os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.Type().IsRegular() {
			return ErrCorrupt
		}
		if strings.HasPrefix(e.Name(), ".tmp-") && validReceiptID(strings.TrimPrefix(e.Name(), ".tmp-")) {
			return os.Remove(s.scrubPath("findings/" + e.Name()))
		}
		_, err := s.readScrubFinding(strings.TrimSuffix(e.Name(), ".json"))
		return err
	}); err != nil {
		return err
	}
	if err = visitDirectory(s.scrubPath(""), func(e os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		if name == "findings" || name == "progress.json" || s.scrubRoot != "" && name == ".lock" || p.State == "running" && name == p.RunID+".jsonl" {
			return nil
		}
		if strings.HasPrefix(name, ".tmp-") && validReceiptID(strings.TrimPrefix(name, ".tmp-")) || strings.HasSuffix(name, ".jsonl") && validReceiptID(strings.TrimSuffix(name, ".jsonl")) {
			return os.Remove(s.scrubPath(name))
		}
		return ErrCorrupt
	}); err != nil {
		return err
	}
	return syncDirectory(s.scrubPath(""))
}

func (s *Store) verifyRunningScrubWorklist(ctx context.Context, p scrubState) error {
	if p.State != "running" {
		return nil
	}
	path := s.scrubPath(p.RunID + ".jsonl")
	f, err := openBackupFile(path)
	if err != nil {
		return ErrCorrupt
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() != p.ManifestBytes {
		return ErrCorrupt
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(contextReader{ctx: ctx, body: f}, api.ObjectNodeScrubManifestMaxBytes+1))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil || n != p.ManifestBytes || hex.EncodeToString(h.Sum(nil)) != p.ManifestSHA256 {
		return ErrCorrupt
	}
	return nil
}

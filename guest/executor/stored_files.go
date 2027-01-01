package executor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// stageStoredInputs receives every input file, even once the disk is full: it
// then drops the rest and returns ENOSPC at the end (see spillWriter).
func stageStoredInputs(ctx context.Context, req executionproto.Request, dir string) error {
	var full error
	for index, f := range req.InputFiles {
		if req.GuestFiles == nil || req.GuestFiles.Receive == nil {
			return errors.New("file receiver unavailable")
		}
		if full != nil {
			if err := req.GuestFiles.Receive(ctx, index, io.Discard); err != nil {
				return err
			}
			continue
		}
		if err := stageStoredInput(ctx, req.GuestFiles, index, filepath.Join(dir, filepath.FromSlash(f.Path))); diskFull(err) {
			full = err
		} else if err != nil {
			return err
		}
	}
	return full
}

// stageStoredInput returns ENOSPC only after it has received the whole file.
func stageStoredInput(ctx context.Context, files *executionproto.GuestFileIO, index int, target string) error {
	file, err := createInputFile(target)
	if diskFull(err) {
		if recvErr := files.Receive(ctx, index, io.Discard); recvErr != nil {
			return recvErr
		}
		return err
	}
	if err != nil {
		return err
	}
	dst := &spillWriter{dst: file}
	err = files.Receive(ctx, index, dst)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if dst.full != nil {
		return dst.full
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Chown(target, guestUID, guestGID); err != nil {
		return os.Chmod(target, 0o644)
	}
	return nil
}

func createInputFile(target string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func collectStoredArtifacts(ctx context.Context, dir string, req executionproto.Request) ([]api.ExecutionArtifact, error) {
	if req.GuestFiles == nil || req.GuestFiles.Send == nil {
		return nil, errors.New("file sender unavailable")
	}
	out := make([]api.ExecutionArtifact, 0, len(req.StoredOutputs))
	var total int64
	for index, selected := range req.StoredOutputs {
		f, err := openArtifact(dir, selected.Path)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		total += info.Size()
		if total > req.MaxArtifactBytes {
			_ = f.Close()
			return nil, executionproto.ErrOutputLimitExceeded
		}
		descriptor, err := req.GuestFiles.Send(ctx, index, f, info.Size())
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		out = append(out, api.ExecutionArtifact{Name: selected.Path, FileID: descriptor.ID, SizeBytes: int(descriptor.SizeBytes), SHA256: descriptor.SHA256})
	}
	return out, nil
}

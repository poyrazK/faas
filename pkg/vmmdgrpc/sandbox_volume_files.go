package vmmdgrpc

// adr: 20261228053000 §3 — schedd asks a node, for agentd, to write files
// uploaded to a named volume into a new version of it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// volumeWriteWait is how long a file write waits for the one before it.
const volumeWriteWait = 5 * time.Second

// WriteSandboxVolumeFiles stores a version of a named volume with the files
// written over its base version. One runs at a time on a node; another waits
// for volumeWriteWait and is then sent elsewhere.
func (s *Server) WriteSandboxVolumeFiles(ctx context.Context, req *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	if s.sandboxVolumes == nil || s.sandboxStorage == nil {
		return nil, status.Error(codes.Unimplemented, "this vmmd keeps no sandbox volumes")
	}
	if err := checkVolumeFiles(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	done, err := s.takeVolumeWrite(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	w := fcvm.SandboxVolumeWrite{AccountID: req.GetAccountId(), VolumeID: req.GetVolumeId(), BaseID: req.GetBaseVersionId(),
		VersionID: req.GetVersionId(), SizeGB: int(req.GetSizeGb())}
	for _, f := range req.GetFiles() {
		w.Files = append(w.Files, fcvm.SandboxVolumeFile{UploadID: f.GetUploadId(), Operation: f.GetOperation(), Path: f.GetPath(), ToPath: f.GetToPath(),
			Recursive: f.GetRecursive(), Mode: f.GetMode(),
			Read: func(ctx context.Context) ([]byte, error) { return s.readVolumeUpload(ctx, req.GetAccountId(), f) }})
	}
	// The volume is made whole beside the live sessions' ones while its
	// files are written.
	release, err := s.sandboxVolumes.Claim([]fcvm.SandboxVolumeClaim{{AccountID: w.AccountID, Key: w.VersionID, SizeGB: w.SizeGB}})
	if errors.Is(err, fcvm.ErrSandboxVolumeDiskFull) {
		return nil, status.Error(codes.ResourceExhausted, "this node has no disk left for another volume")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "the volume's files could not be written")
	}
	defer release()
	started := time.Now()
	b, refused, err := s.sandboxVolumes.WriteFiles(ctx, s.sandboxStorage, w)
	s.ops.Observe("SandboxVolumeWriteFiles", time.Since(started), err)
	if err != nil {
		s.log.Warn("sandbox: write volume files", "volume_id", w.VolumeID, "base_version_id", w.BaseID, "files", len(w.Files), "err", err)
		return nil, status.Error(codes.Unavailable, "the volume's files could not be written")
	}
	resp := &vmmdpb.WriteSandboxVolumeFilesResponse{Stored: len(refused) < len(w.Files)}
	if resp.GetStored() {
		resp.SizeBytes, resp.UploadedBytes = b.Manifest.SizeBytes, b.Stats.BytesUploaded
		resp.DataChunks = int32(len(b.Manifest.ChunkSet())) //nolint:gosec // G115: chunk count of a volume ≤ 1 TB.
	}
	for id, why := range refused {
		resp.Failures = append(resp.Failures, &vmmdpb.SandboxVolumeFileFailure{UploadId: id, Message: why})
	}
	s.log.Info("sandbox: volume files written", "volume_id", w.VolumeID, "version_id", w.VersionID, "files", len(w.Files),
		"refused", len(refused), "uploaded_bytes", resp.GetUploadedBytes(), "ms", time.Since(started).Milliseconds())
	return resp, nil
}

// takeVolumeWrite waits for this node's file write before this one.
func (s *Server) takeVolumeWrite(ctx context.Context) (done func(), err error) {
	busy := time.NewTimer(volumeWriteWait)
	defer busy.Stop()
	select {
	case s.volumeWrite <- struct{}{}:
		return func() { <-s.volumeWrite }, nil
	case <-busy.C:
		return nil, status.Error(codes.ResourceExhausted, "this node is writing another volume's files")
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

func checkVolumeFiles(req *vmmdpb.WriteSandboxVolumeFilesRequest) error {
	for _, id := range []string{req.GetAccountId(), req.GetVolumeId(), req.GetVersionId()} {
		if uuid.Validate(id) != nil {
			return errors.New("account_id, volume_id and version_id must be UUIDs")
		}
	}
	files := req.GetFiles()
	switch {
	case req.GetBaseVersionId() != "" && uuid.Validate(req.GetBaseVersionId()) != nil:
		return errors.New("base_version_id must be a UUID")
	case req.GetSizeGb() < fcvm.SandboxVolumeMinGB || req.GetSizeGb() > fcvm.SandboxVolumeMaxGB:
		return errors.New("size_gb is out of range")
	case len(files) == 0 || len(files) > api.SandboxVolumeUploadBatchFiles:
		return fmt.Errorf("a version takes 1 to %d files", api.SandboxVolumeUploadBatchFiles)
	}
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if uuid.Validate(f.GetUploadId()) != nil || seen[f.GetUploadId()] {
			return errors.New("each file needs an upload_id of its own")
		}
		seen[f.GetUploadId()] = true
		if err := checkVolumeOperation(f); err != nil {
			return err
		}
		if f.GetSizeBytes() < 0 || f.GetSizeBytes() > int64(api.SandboxVolumeUploadMaxBytes) {
			return errors.New("a file's size is out of range")
		}
	}
	return nil
}

func checkVolumeOperation(f *vmmdpb.SandboxVolumeFile) error {
	if op := f.GetOperation(); op != "" && !slices.Contains(api.SandboxVolumeOperations, op) {
		return fmt.Errorf("unknown operation %q", op)
	}
	if err := guestdisk.CheckPath(f.GetPath()); err != nil {
		return err
	}
	if f.GetOperation() == api.SandboxVolumeMoveFile {
		return guestdisk.CheckPath(f.GetToPath())
	}
	return nil
}

// readVolumeUpload reads an upload's bytes and checks them against what apid
// received.
func (s *Server) readVolumeUpload(ctx context.Context, accountID string, f *vmmdpb.SandboxVolumeFile) ([]byte, error) {
	rc, err := s.sandboxStorage.Get(ctx, volbackup.UploadKey(accountID, f.GetUploadId()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, f.GetSizeBytes()+1))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); int64(len(data)) != f.GetSizeBytes() || hex.EncodeToString(sum[:]) != f.GetSha256() {
		return nil, errors.New("the stored bytes are not the uploaded ones")
	}
	return data, nil
}

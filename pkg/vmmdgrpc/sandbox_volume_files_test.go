package vmmdgrpc_test

// adr: 20261228053000 §3 — vmmd checks a volume file write before it touches
// a volume: UUIDs, a size, 1 to a version's files, each with an upload of its
// own and a path the edit tool's script can carry. A vmmd without volumes
// refuses it, and one that cannot write it answers Unavailable, so agentd
// tries again.

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

func volumeFile(path string) *vmmdpb.SandboxVolumeFile {
	return &vmmdpb.SandboxVolumeFile{UploadId: uuid.NewString(), Path: path, Mode: 0o644, Sha256: strings.Repeat("a", 64)}
}

func TestWriteSandboxVolumeFilesIsChecked(t *testing.T) {
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cli := newVolumeClient(t, &sandboxRunVMM{}, fcvm.NewSandboxVolumes(t.TempDir()), store)
	request := func(edit func(*vmmdpb.WriteSandboxVolumeFilesRequest)) codes.Code {
		req := &vmmdpb.WriteSandboxVolumeFilesRequest{AccountId: uuid.NewString(), VolumeId: uuid.NewString(), VersionId: uuid.NewString(),
			SizeGb: 1, Files: []*vmmdpb.SandboxVolumeFile{volumeFile("/a")}}
		edit(req)
		_, err := cli.WriteSandboxVolumeFiles(context.Background(), req)
		return status.Code(err)
	}
	for name, edit := range map[string]func(*vmmdpb.WriteSandboxVolumeFilesRequest){
		"account":        func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.AccountId = "../a" },
		"volume":         func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.VolumeId = "data" },
		"version":        func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.VersionId = "" },
		"base":           func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.BaseVersionId = "v1" },
		"no size":        func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.SizeGb = 0 },
		"no files":       func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files = nil },
		"relative path":  func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files[0].Path = "a" },
		"script in path": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files[0].Path = "/a\nrm /b" },
		"a large file": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) {
			r.Files[0].SizeBytes = int64(api.SandboxVolumeUploadMaxBytes) + 1
		},
		"no upload": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files[0].UploadId = "" },
		"one upload twice": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) {
			r.Files = append(r.Files, r.Files[0])
		},
		"unknown operation": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files[0].Operation = "chmod" },
		"move to nowhere":   func(r *vmmdpb.WriteSandboxVolumeFilesRequest) { r.Files[0].Operation = "move" },
		"script in to_path": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) {
			r.Files[0].Operation, r.Files[0].ToPath = "move", "/a\nrm /b"
		},
		"too many files": func(r *vmmdpb.WriteSandboxVolumeFilesRequest) {
			for range api.SandboxVolumeUploadBatchFiles {
				r.Files = append(r.Files, volumeFile("/b"))
			}
		},
	} {
		if got := request(edit); got != codes.InvalidArgument {
			t.Errorf("%s: %v", name, got)
		}
	}
	// It passes the checks; this vmmd has no edit sandbox.
	if got := request(func(*vmmdpb.WriteSandboxVolumeFilesRequest) {}); got != codes.Unavailable {
		t.Errorf("a write that fails: %v", got)
	}
	cli = newVolumeClient(t, &sandboxRunVMM{}, nil)
	if got := request(func(*vmmdpb.WriteSandboxVolumeFilesRequest) {}); got != codes.Unimplemented {
		t.Errorf("a vmmd without volumes: %v", got)
	}
}

// A write waits a little for the one before it, then schedd is told the node
// is busy.
func TestWriteSandboxVolumeFilesBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := vmmdgrpc.New(&sandboxRunVMM{}, wire.NewOpsMetrics("vmmd_volume_files_busy_test"), "1.0.0", nil).WithSandboxVolumes(fcvm.NewSandboxVolumes(t.TempDir()))
		done, err := s.TakeVolumeWrite(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		if _, err := s.TakeVolumeWrite(t.Context()); status.Code(err) != codes.ResourceExhausted || time.Since(started) > 10*time.Second {
			t.Fatalf("a second write: %v after %s", err, time.Since(started))
		}
		time.AfterFunc(time.Second, done)
		done, err = s.TakeVolumeWrite(t.Context())
		if err != nil {
			t.Fatalf("after the first: %v", err)
		}
		done()
	})
}

// apid refuses exactly the upload paths the edit tool refuses, and reads
// them as the customer does.
func TestSandboxVolumeUploadPathsMatchTheEditTool(t *testing.T) {
	for _, p := range []string{"/a", "/a/b.c", "/A_-@+9/x", "/.hidden", "/a..b", "", "/", "a", "a/b", "/a/", "//a", "/a/../b", "/./a", "/..", "/a b",
		"/a\nb", `/a"b`, `/a\b`, "/é", "/a;b", "/a\x00b", "/" + strings.Repeat("a", 255), "/" + strings.Repeat("a", 256),
		"/" + strings.Repeat("a/", 40) + "a", "/" + strings.Repeat("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/", 21) + "a", "/-a", "/<1>"} {
		tool, front := guestdisk.CheckPath(p) == nil, api.SandboxVolumeUploadPathProblem(p) == ""
		if front && !tool {
			t.Errorf("%q: apid takes it and the edit tool does not", p)
		}
	}
}

// adr: 20261214155209 §2 — GET /v1/sandboxes/{id}/stats answers the node's
// samples of a running session, never resumes a paused one and never
// reaches the guest.
package sandboxdata_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

func (f *fakeVmmd) SandboxStats(_ context.Context, req *vmmdpb.SandboxStatsRequest) (*vmmdpb.SandboxStatsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetInstance() != "vm-1" || req.GetSandboxId() != "sbx-1" {
		return nil, status.Error(codes.NotFound, "no such sandbox session")
	}
	return f.stats, f.statsErr
}

func TestStatsAnswersTheNodesSamples(t *testing.T) {
	f := newFixture(t)
	at := testNow.Add(-5 * time.Second)
	f.vmmd.stats = &vmmdpb.SandboxStatsResponse{Frozen: true, Vcpus: 2, MemoryLimitMb: 2048, IntervalSeconds: 5,
		Samples: []*vmmdpb.SandboxStatsSample{
			{At: timestamppb.New(at.Add(-5 * time.Second)), CpuPercent: 10, MemoryBytes: 100 << 20},
			{At: timestamppb.New(at), CpuPercent: 50, MemoryBytes: 200 << 20, RxBytes: 7, TxBytes: 9},
		},
		DiskUsedBytes: 1 << 30, DiskTotalBytes: 4 << 30, DiskAt: timestamppb.New(at)}
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/stats", f.token(t, placed()), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats = %d %s", rec.Code, rec.Body)
	}
	var got api.SandboxStats
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SandboxID != "sbx-1" || got.State != api.SandboxStatsFrozen || got.VCPUs != 2 || got.MemoryLimitMB != 2048 ||
		got.IntervalSeconds != 5 || len(got.History) != 2 || got.Current == nil || got.Current.CPUPercent != 50 ||
		got.Current.RxBytes != 7 || got.Current.TxBytes != 9 || !got.Current.At.Equal(at) ||
		got.Disk == nil || got.Disk.UsedBytes != 1<<30 || got.Disk.TotalBytes != 4<<30 {
		t.Fatalf("stats = %+v", got)
	}
	if len(f.vmmd.seen) != 0 {
		t.Fatalf("stats reached the guest: %+v", f.vmmd.seen)
	}
}

func TestStatsWithoutSamplesOrDisk(t *testing.T) {
	f := newFixture(t)
	f.vmmd.stats = &vmmdpb.SandboxStatsResponse{Vcpus: 1, IntervalSeconds: 5}
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/stats", f.token(t, placed()), nil)
	var got api.SandboxStats
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.State != api.SandboxStatsRunning ||
		got.Current != nil || got.Disk != nil || got.History == nil {
		t.Fatalf("stats = %d %s", rec.Code, rec.Body)
	}
}

func TestStatsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not running there", status.Error(codes.NotFound, "gone"), http.StatusConflict, api.CodeSandboxNotReady},
		{"older vmmd", status.Error(codes.Unimplemented, "no"), http.StatusUnprocessableEntity, api.CodeSandboxUnsupported},
		{"node failed", status.Error(codes.Unavailable, "down"), http.StatusServiceUnavailable, api.CodeInternal},
	} {
		f := newFixture(t)
		f.vmmd.statsErr = tc.err
		rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/stats", f.token(t, placed()), nil)
		if rec.Code != tc.status || problemCode(t, rec) != tc.code {
			t.Errorf("%s: stats = %d %s, want %d %s", tc.name, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
}

// A paused session's token names no VM: stats answers not ready and never
// asks to resume it.
func TestStatsNeverResumesAPausedSession(t *testing.T) {
	res := &fakeResumer{fresh: "x"}
	f := newFixture(t, withResumer(res))
	c := placed()
	c.NodeID, c.InstanceID = "", ""
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/stats", f.token(t, c), nil)
	if rec.Code != http.StatusConflict || problemCode(t, rec) != api.CodeSandboxNotReady {
		t.Fatalf("stats of a paused session = %d %s", rec.Code, rec.Body)
	}
	if got := res.asked(); len(got) != 0 {
		t.Fatalf("stats asked to resume: %v", got)
	}
}

// ADR-570: a stats answer is enrolled and stamped like any call's, though
// the route never resumes.
func TestStatsIsAdmittedAndStamped(t *testing.T) {
	rec := &admitRecorder{}
	f := newFixture(t, func(h *sandboxdata.Handler) { h.Admit = rec.admit })
	f.vmmd.stats = &vmmdpb.SandboxStatsResponse{Vcpus: 1, IntervalSeconds: 5}
	res := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/stats", f.token(t, placed()), nil)
	if res.Code != http.StatusOK || res.Header().Get("X-Faas-Traffic-Security") != "v1;test-acct-1" {
		t.Fatalf("stats = %d, stamp %q", res.Code, res.Header().Get("X-Faas-Traffic-Security"))
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.accounts) != 1 || rec.released != 1 {
		t.Fatalf("admit calls = %v, releases = %d", rec.accounts, rec.released)
	}
}

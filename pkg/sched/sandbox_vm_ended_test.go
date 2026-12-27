// adr: 20261116191801 amendment "headroom scales with RAM" — vmmd ends a
// booted session's stream NotFound when its VM is gone; before the boot
// NotFound keeps its old meaning.
package sched_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

type endedVmmd struct {
	vmmdpb.UnimplementedVmmdServer
	boots bool
	code  codes.Code
}

func (v *endedVmmd) RunSandbox(stream vmmdpb.Vmmd_RunSandboxServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	if v.boots {
		if err := stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Booted{Booted: &vmmdpb.RunSandboxBooted{
			Method: vmmdpb.WakeMethod_WAKE_COLD_BOOT}}}); err != nil {
			return err
		}
	}
	return status.Error(v.code, "ended")
}

func TestVMMClientSaysWhenASessionVMEnded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		vmmd  *endedVmmd
		ended bool
	}{
		{"after the boot", &endedVmmd{boots: true, code: codes.NotFound}, true},
		{"before the boot", &endedVmmd{code: codes.NotFound}, false},
		{"a broken stream", &endedVmmd{boots: true, code: codes.Unavailable}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := grpc.NewServer()
			vmmdpb.RegisterVmmdServer(srv, tc.vmmd)
			lis := bufconn.Listen(1 << 20)
			go func() { _ = srv.Serve(lis) }()
			t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
			conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = sched.NewVMMClient(conn).RunSandbox(ctx, sched.SandboxSpec{Instance: "sandbox-1", SandboxID: "1"},
				sched.SandboxHooks{}, make(chan sched.SandboxControl))
			if err == nil || errors.Is(err, sched.ErrSandboxVMEnded) != tc.ended {
				t.Fatalf("RunSandbox = %v, want ErrSandboxVMEnded %v", err, tc.ended)
			}
		})
	}
}

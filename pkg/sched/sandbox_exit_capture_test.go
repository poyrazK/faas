// adr: 20261227155200 §3 — the close carries the exit capture to vmmd, and a
// paused frame that ends the stream after it is a clean end.
package sched_test

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

type exitVmmd struct {
	vmmdpb.UnimplementedVmmdServer
	closed chan string
}

func (v *exitVmmd) RunSandbox(stream vmmdpb.Vmmd_RunSandboxServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	if err := stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Booted{Booted: &vmmdpb.RunSandboxBooted{
		Method: vmmdpb.WakeMethod_WAKE_COLD_BOOT}}}); err != nil {
		return err
	}
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	v.closed <- frame.GetClose().GetExitCaptureId()
	return stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Paused{Paused: &vmmdpb.RunSandboxPaused{
		Snapshot: &vmmdpb.AgentRunSnapshot{StorageKey: "mem"}, DiskOnly: true}}})
}

func TestVMMClientClosesWithAnExitCapture(t *testing.T) {
	vmmd := &exitVmmd{closed: make(chan string, 1)}
	srv := grpc.NewServer()
	vmmdpb.RegisterVmmdServer(srv, vmmd)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	control := make(chan sched.SandboxControl, 1)
	control <- sched.SandboxControl{Op: sched.SandboxOpClose, CaptureID: "capture-1"}
	var paused *sched.SandboxPaused
	err = sched.NewVMMClient(conn).RunSandbox(ctx, sched.SandboxSpec{Instance: "sandbox-1", SandboxID: "1"},
		sched.SandboxHooks{Paused: func(_ context.Context, p sched.SandboxPaused) error { paused = &p; return nil }}, control)
	if err != nil || paused == nil || !paused.DiskOnly {
		t.Fatalf("RunSandbox = %v, paused %+v", err, paused)
	}
	if got := <-vmmd.closed; got != "capture-1" {
		t.Fatalf("vmmd's close named %q", got)
	}
}

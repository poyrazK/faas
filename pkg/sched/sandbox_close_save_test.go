// adr: 20261128180713 §2 — after close, schedd still relays a browser
// profile save's grant and record to vmmd, and nothing else.
package sched_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

// closeSaveVmmd answers close as vmmd does for a read_write browser
// profile: it asks for a save and ends the stream once the save is
// recorded.
type closeSaveVmmd struct {
	vmmdpb.UnimplementedVmmdServer
	grant    *vmmdpb.RunSandboxPersistGrant
	recorded *vmmdpb.RunSandboxPersistRecorded
}

func (v *closeSaveVmmd) RunSandbox(stream vmmdpb.Vmmd_RunSandboxServer) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	_ = stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Booted{Booted: &vmmdpb.RunSandboxBooted{BootMs: 5}}})
	if msg, err := stream.Recv(); err != nil || msg.GetClose() == nil {
		return errors.New("expected close")
	}
	_ = stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PersistRequested{PersistRequested: &vmmdpb.RunSandboxPersistRequested{
		RequestId: "p1", Kind: sched.SandboxPersistBrowserProfile}}})
	msg, err := stream.Recv()
	if err != nil || msg.GetPersistGrant() == nil {
		return errors.New("expected a grant after close")
	}
	v.grant = msg.GetPersistGrant()
	_ = stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PersistDone{PersistDone: &vmmdpb.RunSandboxPersistDone{
		RequestId: "p1", SnapshotId: v.grant.GetSnapshotId(), Bytes: 7, Sha256: "ff", SealedKey: []byte("k")}}})
	if msg, err = stream.Recv(); err != nil || msg.GetPersistRecorded() == nil {
		return errors.New("expected a record after close")
	}
	v.recorded = msg.GetPersistRecorded()
	return nil
}

func TestVMMClientRelaysAProfileSaveAfterClose(t *testing.T) {
	fake := &closeSaveVmmd{}
	srv := grpc.NewServer()
	vmmdpb.RegisterVmmdServer(srv, fake)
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
	control := make(chan sched.SandboxControl, 4)
	hooks := sched.SandboxHooks{
		Booted: func(context.Context, sched.SandboxBooted) error {
			control <- sched.SandboxClose
			return nil
		},
		PersistRequested: func(_ context.Context, r sched.SandboxPersistRequest) error {
			id, kind := r.RequestID, r.Kind
			if kind != sched.SandboxPersistBrowserProfile {
				return errors.New("want a profile save")
			}
			// A freeze after close is not sent on.
			control <- sched.SandboxFreeze
			control <- sched.SandboxControl{Op: sched.SandboxOpPersistGrant, PersistGrant: &sched.SandboxPersistGrant{
				RequestID: id, SnapshotID: "save", StorageKey: "k", MaxBytes: 9}}
			return nil
		},
		PersistDone: func(_ context.Context, d sched.SandboxPersistDone) error {
			control <- sched.SandboxControl{Op: sched.SandboxOpPersistRecorded, PersistRecorded: &sched.SandboxPersistRecorded{
				RequestID: d.RequestID, Recorded: true}}
			return nil
		},
	}
	spec := sched.SandboxSpec{Instance: "sandbox-1", SandboxID: "1", Browser: true}
	if err := sched.NewVMMClient(conn).RunSandbox(ctx, spec, hooks, control); err != nil {
		t.Fatal(err)
	}
	if fake.grant.GetSnapshotId() != "save" || !fake.recorded.GetRecorded() {
		t.Fatalf("grant %v, recorded %v", fake.grant, fake.recorded)
	}
}

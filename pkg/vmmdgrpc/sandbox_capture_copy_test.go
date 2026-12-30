package vmmdgrpc_test

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// copyVMM answers capture copies with err, once gate lets them.
type copyVMM struct {
	*sandboxRunVMM
	err     error
	running chan struct{}
	gate    chan struct{}
}

func (v *copyVMM) CopySandboxCapture(context.Context, string, string) (int, error) {
	if v.gate != nil {
		v.running <- struct{}{}
		<-v.gate
	}
	return 3, v.err
}

func TestCopySandboxCaptureAnswers(t *testing.T) {
	req := &vmmdpb.CopySandboxCaptureRequest{AccountId: "a", StorageKey: "k"}
	for _, tc := range []struct {
		name string
		err  error
		want codes.Code
	}{
		{"copied", nil, codes.OK},
		{"another key", fcvm.ErrNotSandboxCapture, codes.InvalidArgument},
		{"store down", errors.New("503"), codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newVolumeClient(t, &copyVMM{sandboxRunVMM: &sandboxRunVMM{}, err: tc.err}, nil)
			resp, err := cli.CopySandboxCapture(t.Context(), req)
			if status.Code(err) != tc.want || err == nil && resp.GetFetched() != 3 {
				t.Fatalf("answer = %v, %v", resp, err)
			}
		})
	}
	bare := newVolumeClient(t, &sandboxRunVMM{}, nil)
	if _, err := bare.CopySandboxCapture(t.Context(), req); status.Code(err) != codes.Unimplemented {
		t.Fatalf("a vmmd without copies = %v", err)
	}
}

func TestCopySandboxCaptureIsBounded(t *testing.T) {
	vmm := &copyVMM{sandboxRunVMM: &sandboxRunVMM{}, running: make(chan struct{}, 8), gate: make(chan struct{})}
	cli := newVolumeClient(t, vmm, nil)
	done := make(chan error, api.SandboxCaptureCopiesMax)
	for range api.SandboxCaptureCopiesMax {
		go func() {
			_, err := cli.CopySandboxCapture(context.Background(), &vmmdpb.CopySandboxCaptureRequest{})
			done <- err
		}()
		<-vmm.running
	}
	ctx, cancel := context.WithCancel(t.Context())
	extra := make(chan error, 1)
	go func() {
		_, err := cli.CopySandboxCapture(ctx, &vmmdpb.CopySandboxCaptureRequest{})
		extra <- err
	}()
	cancel()
	if err := <-extra; status.Code(err) != codes.Canceled || len(vmm.running) != 0 {
		t.Fatalf("a copy over the bound = %v, %d running", err, len(vmm.running))
	}
	close(vmm.gate)
	for range api.SandboxCaptureCopiesMax {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

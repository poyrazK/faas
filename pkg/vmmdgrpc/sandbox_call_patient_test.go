// adr: 20261027090013 §4 — a customer's call connects patiently; a passive
// watch, which nothing keeps the VM awake for, has one short try.
package vmmdgrpc_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// patientVMM is a sandboxVMM that counts how it was dialed.
type patientVMM struct {
	*sandboxVMM
	short, patient atomic.Int64
}

func (v *patientVMM) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	v.short.Add(1)
	return v.sandboxVMM.DialSandboxSession(ctx, instance, sandboxID)
}

func (v *patientVMM) DialSandboxSessionPatiently(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	v.patient.Add(1)
	return v.sandboxVMM.DialSandboxSession(ctx, instance, sandboxID)
}

func TestSandboxCallConnectsPatientlyUnlessPassive(t *testing.T) {
	watch := sandboxproto.Request{Op: sandboxproto.OpFileWatch, Path: "app", Recursive: true, TimeoutMillis: 5000}
	passive := watch
	passive.Passive = true
	for _, tc := range []struct {
		name           string
		req            sandboxproto.Request
		short, patient int64
	}{
		{"a command", sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"true"}, TimeoutMillis: 1000, MaxOutputBytes: 1024}, 0, 1},
		{"a watch", watch, 0, 1},
		{"a passive watch", passive, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmm := &patientVMM{sandboxVMM: &sandboxVMM{fakeVMM: &fakeVMM{}}}
			if _, err := sandboxCall(t, newExecutionClient(t, vmm), sandboxStart(t, "sbx-1", tc.req)); err != nil {
				t.Fatal(err)
			}
			if tc.req.Op == sandboxproto.OpFileWatch {
				<-watchStarted // Other tests share it.
			}
			if vmm.short.Load() != tc.short || vmm.patient.Load() != tc.patient {
				t.Fatalf("%d short dials and %d patient ones, want %d and %d", vmm.short.Load(), vmm.patient.Load(), tc.short, tc.patient)
			}
		})
	}
}

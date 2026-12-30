package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestExecutionTemplateCannotAcceptAnExecution(t *testing.T) {
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{}, "1.7.0", nil, nil)
	m.live["template"] = &Instance{ExecutionOnly: true, executionTemplateOnly: true}
	_, err := m.ExecuteExecution(t.Context(), "template", executionproto.Request{Version: executionproto.Version, ExecutionID: "template", Runtime: api.ExecutionRuntimeNode24, Source: "private", Input: json.RawMessage(`null`), TimeoutMS: 1000, MaxOutput: 1024, NetworkMode: api.ExecutionNetworkNone})
	if !errors.Is(err, ErrExecutionInstanceNotFound) {
		t.Fatalf("template accepted execution payload: %v", err)
	}
}

var errCaptureObserved = errors.New("observed")

// captureVMM stops a template capture once its guest has booted.
type captureVMM struct {
	*fakeVMM
	store    storage.StorageBackend
	observed func(instance string)
}

func (v *captureVMM) executionTemplateStorage(context.Context, string) (storage.StorageBackend, error) {
	return v.store, nil
}

func (v *captureVMM) beginExecutionTemplateFlight(ctx context.Context, _, _ string) (context.Context, error) {
	return ctx, nil
}

func (v *captureVMM) finishExecutionTemplateFlight(context.Context, string, string) error { return nil }

func (v *captureVMM) WaitExecutionTemplateReady(_ context.Context, instance string, _ time.Duration) error {
	v.observed(instance)
	return errCaptureObserved
}

// adr: 20261224160000 — amendment 1: a networked template's guest has a network
// device and may reach no name; a plain one has no device.
func TestExecutionTemplateCaptureNetwork(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	for _, networked := range []bool{false, true} {
		store, err := storage.NewLocalStorageBackend(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		const base = "base/runner-node24.ext4"
		if err := store.Put(t.Context(), wire.ScanKeyForBaseKey(base), strings.NewReader(`{"image":"fixture","findings":{"CRITICAL":0},"fix_available_findings":{"CRITICAL":0}}`)); err != nil {
			t.Fatal(err)
		}
		vmm := &captureVMM{fakeVMM: &fakeVMM{}, store: store}
		m := newTestManager(&fakeInputRunner{}, vmm)
		m.storage = store
		seen := false
		vmm.observed = func(id string) {
			seen = true
			m.mu.Lock()
			inst := m.live[id]
			m.mu.Unlock()
			if inst == nil || !executionNetworkIs(inst, networked) {
				t.Fatalf("networked %t: instance %+v", networked, inst)
			}
			for _, name := range []string{"example.com", "www.example.com", "example.org"} {
				if web, ports := api.SandboxEgressNamePorts(inst.webAllow, inst.webDeny, name); networked && (web || len(ports) > 0) {
					t.Fatalf("the capture's guest may reach %s", name)
				}
			}
			// adr: 171 — amendment 15: the template holds its Runs' disk.
			if spec := vmm.coldBootSpecs[0]; spec.SandboxLayerBytes != api.ExecutionDriveBytes(64) {
				t.Fatalf("capture drive = %d bytes", spec.SandboxLayerBytes)
			}
			if spec := vmm.coldBootSpecs[0]; spec.Networkless == networked {
				t.Fatalf("networked %t: cold boot spec %+v", networked, spec)
			}
		}
		_, _, err = m.CaptureExecutionTemplate(t.Context(), ExecutionTemplateCapture{
			AccountID: uuid.NewString(), Runtime: string(api.ExecutionRuntimeNode24), BaseKey: base, LayerKey: "layers/run-node24.ext4",
			KernelDigest: strings.Repeat("a", 64), BaseDigest: strings.Repeat("b", 64), MemoryMB: 128, EphemeralDiskMB: 64, Networked: networked,
		})
		if !errors.Is(err, errCaptureObserved) || !seen {
			t.Fatalf("networked %t: capture = %v, observed %t", networked, err, seen)
		}
	}
}

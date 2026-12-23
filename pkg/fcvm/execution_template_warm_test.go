package fcvm

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// warmWaitVMM answers the wait for a template guest's imports.
type warmWaitVMM struct {
	*fakeVMM
	err   error
	waits int
}

func (v *warmWaitVMM) WaitExecutionTemplateWarm(context.Context, string, time.Duration) error {
	v.waits++
	return v.err
}

// adr: 171 — only a data template waits for its imports, and one that never
// reports them is still captured.
func TestExecutionTemplateWaitsForDataImports(t *testing.T) {
	data := storagekey.ExecutionMarkerLayer(string(api.ExecutionProfilePythonDataV1))
	exited := errors.New("the guest exited")
	for name, tc := range map[string]struct {
		layer  string
		err    error
		waits  int
		want   error
		warned bool
	}{
		"plain runtime":     {layer: "layers/run-python313.ext4", err: exited},
		"imported":          {layer: data, waits: 1},
		"never reported":    {layer: data, err: context.DeadlineExceeded, waits: 1, warned: true},
		"guest exited":      {layer: data, err: exited, waits: 1, want: exited},
		"capture cancelled": {layer: data, err: context.Canceled, waits: 1, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			vmm := &warmWaitVMM{fakeVMM: &fakeVMM{}, err: tc.err}
			m := newTestManagerWithLog(&fakeRunner{}, vmm, captureWarningLog(&log))
			err := m.awaitExecutionTemplateWarm(t.Context(), "template", ExecutionTemplateCapture{LayerKey: tc.layer})
			if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) || vmm.waits != tc.waits {
				t.Fatalf("err = %v after %d waits, want %v after %d", err, vmm.waits, tc.want, tc.waits)
			}
			if warned := bytes.Contains(log.Bytes(), []byte("without its profile imported")); warned != tc.warned {
				t.Fatalf("warned = %t, want %t: %s", warned, tc.warned, log.String())
			}
		})
	}
}

package fcvm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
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
		"import failed":     {layer: data, err: errExecutionImportFailed, waits: 1, warned: true},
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

// adr: 171 — amendment 15: a template with the marker layer's 10 MB is not
// captured.
func TestWaitExecutionTemplateReadyRefusesAnUngrownDisk(t *testing.T) {
	for name, tc := range map[string]struct {
		console string
		want    error
	}{
		"grown":     {console: "guest-init: stage execution-ready\n"},
		"not grown": {console: "guest-init: stage execution-disk-not-grown\nguest-init: stage execution-ready\n", want: errExecutionDiskNotGrown},
	} {
		t.Run(name, func(t *testing.T) {
			console := filepath.Join(t.TempDir(), "console.log")
			if err := os.WriteFile(console, []byte(tc.console), 0o600); err != nil {
				t.Fatal(err)
			}
			v := &JailerVMM{recs: map[string]*instanceRecord{"template": {consolePath: console, done: make(chan struct{})}}}
			if err := v.WaitExecutionTemplateReady(t.Context(), "template", time.Second); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// A failed import reaches vmmd: the guest settles either way, and only the
// earlier stage line tells the two apart.
func TestWaitExecutionTemplateWarmReportsAFailedImport(t *testing.T) {
	for name, tc := range map[string]struct {
		console string
		want    error
	}{
		"imported": {console: "guest-init: stage execution-ready\nguest-init: stage execution-warm\n"},
		"failed":   {console: "guest-init: stage execution-ready\nguest-init: stage execution-import-failed\nguest-init: stage execution-warm\n", want: errExecutionImportFailed},
	} {
		t.Run(name, func(t *testing.T) {
			console := filepath.Join(t.TempDir(), "console.log")
			if err := os.WriteFile(console, []byte(tc.console), 0o600); err != nil {
				t.Fatal(err)
			}
			v := &JailerVMM{recs: map[string]*instanceRecord{"template": {consolePath: console, done: make(chan struct{})}}}
			if err := v.WaitExecutionTemplateWarm(t.Context(), "template", time.Second); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

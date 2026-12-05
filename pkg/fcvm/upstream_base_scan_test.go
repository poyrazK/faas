package fcvm

// adr: 20261205152258

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ADR-20261205152258: an upstream base holds the customer's chosen public
// image, so its findings and a failed scan admit the boot (as the same bytes
// in a full rootfs do). A missing or incomplete sidecar still refuses, and a
// Gregale runner base with the same finding still refuses.
func TestBringUpScanCheck_UpstreamBaseFindingsAdmit(t *testing.T) {
	const upstreamKey = "base/upstream-node22-alpine-0123456789abcdef01234567-amd64.ext4"
	sidecar := func(critical int) []byte {
		blob, err := json.Marshal(map[string]any{
			"image":                  "docker.io/library/node@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"findings":               map[string]int{"CRITICAL": critical},
			"fix_available_findings": map[string]int{"CRITICAL": critical},
		})
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	for _, tc := range []struct {
		name    string
		key     string
		blob    []byte
		wantErr bool
	}{
		{name: "upstream critical admits", key: upstreamKey, blob: sidecar(3)},
		{name: "upstream failed scan admits", key: upstreamKey, blob: sidecar(wire.BaseScanFailedCount)},
		{name: "upstream clean admits", key: upstreamKey, blob: sidecar(0)},
		{name: "upstream missing sidecar refuses", key: upstreamKey, wantErr: true},
		{name: "upstream incomplete sidecar refuses", key: upstreamKey, blob: []byte(`{"image":"x","findings":{}}`), wantErr: true},
		{name: "runner critical still refuses", key: "base/runner-node22-amd64.ext4", blob: sidecar(3), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blobs := map[string][]byte{}
			if tc.blob != nil {
				blobs[wire.ScanKeyForBaseKey(tc.key)] = tc.blob
			}
			m := &Manager{}
			m.WithStorage(&memStorage{blobs: blobs})
			grace, err := m.bringUpScanCheck(context.Background(), tc.key)
			if tc.wantErr {
				var p *api.Problem
				if !errors.As(err, &p) || p.Code != api.CodeScanCritical {
					t.Fatalf("bringUpScanCheck = (%t, %v), want a scan_critical refusal", grace, err)
				}
				return
			}
			if err != nil || grace {
				t.Fatalf("bringUpScanCheck = (%t, %v), want (false, nil)", grace, err)
			}
		})
	}
}

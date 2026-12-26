//go:build metal

// adr: 958 — amendment 2026-12-24: an app whose root filesystem carries no
// tracing bootstrap (Dockerfile and image deploys, upstream bases) is traced
// by the bundle guest-init writes out, after a cold boot and after a snapshot
// restore, and is left alone when tracing is off.
package fcvm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// tracingBundleNodeApp has no tracing code. / makes one HTTP call of its own.
const tracingBundleNodeApp = `
const fs = require('fs');
const http = require('http');
http.createServer((req, res) => {
  if (req.url === '/state') {
    return res.end(JSON.stringify({
      uid: process.getuid(), options: process.env.NODE_OPTIONS || '',
      image: fs.existsSync('/opt/gregale/tracing'), bundle: fs.existsSync('/run/guest-init/tracing'),
    }));
  }
  if (req.url === '/inner') return res.end('inner');
  http.get('http://127.0.0.1:8080/inner', (inner) => { inner.resume(); inner.on('end', () => res.end('ok')); });
}).listen(8080, '0.0.0.0');
`

type tracingBundleSpans struct {
	mu     sync.Mutex
	bodies map[string][][]byte
}

func (s *tracingBundleSpans) add(instance string, codec byte, body []byte) {
	if codec == api.TraceCodecGzipProtobuf || codec == api.TraceCodecGzipJSON {
		if zr, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
			if plain, err := io.ReadAll(zr); err == nil {
				body = plain
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[instance] = append(s.bodies[instance], append([]byte{codec}, body...))
}

func (s *tracingBundleSpans) from(instance string) [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[instance]
}

// has reports whether instance exported spans that joined traceID and name
// the app's own call.
func (s *tracingBundleSpans) has(instance, traceID string) bool {
	raw, _ := hex.DecodeString(traceID)
	for _, body := range s.from(instance) {
		if (bytes.Contains(body, raw) || bytes.Contains(body, []byte(traceID))) && bytes.Contains(body, []byte("/inner")) {
			return true
		}
	}
	return false
}

func tracingBundleRequest(t *testing.T, inst *Instance, traceID string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+inst.Lease.HostIP.String()+":8080/", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Unsampled, as the gateway sends it.
	req.Header.Set("Traceparent", "00-"+traceID+"-00f067aa0ba902b7-00")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s: GET /: %v", inst.Lease.Instance, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10)); string(body) != "ok" {
		t.Fatalf("GET / = %d %q", resp.StatusCode, body)
	}
}

func (s *tracingBundleSpans) wait(t *testing.T, instance, traceID string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if s.has(instance, traceID) {
			return
		}
	}
	t.Fatalf("%s: no span of trace %s; got %d exports", instance, traceID, len(s.from(instance)))
}

func TestMetalTracingBundleNode(t *testing.T) {
	rig := newIssueMetalRig(t, "FAAS_TEST_TRACING_PLAIN_NODE_BASE")
	spans := &tracingBundleSpans{bodies: map[string][][]byte{}}
	rig.host.spans = spans.add
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	manifest := func(tracing *api.TracingConfig) api.AppManifest {
		return api.AppManifest{
			Entrypoint: []string{"node", "/app/server.js"}, WorkingDir: "/app", Port: 8080,
			RestartPolicy: api.RestartPolicyNo, Tracing: tracing,
		}
	}
	files := map[string]string{"server.js": tracingBundleNodeApp}
	type appState struct {
		UID           int
		Options       string
		Image, Bundle bool
	}
	readState := func(t *testing.T, inst *Instance) appState {
		t.Helper()
		_, body := issueMetalGet(t, inst, "/state")
		t.Logf("app sees %s", body)
		var state appState
		if err := json.Unmarshal([]byte(body), &state); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if state.Image {
			t.Fatal("FAAS_TEST_TRACING_PLAIN_NODE_BASE carries its own bootstrap; name a base without /opt/gregale/tracing")
		}
		return state
	}

	t.Run("cold boot and restore", func(t *testing.T) {
		const name, restored = "trace-prime", "trace-restored"
		layer := rig.layer(t, manifest(&api.TracingConfig{Enabled: true}), files, "")
		inst := rig.boot(t, ctx, ColdBootRequest{Instance: name, LayerKey: layer})
		if state := readState(t, inst); state.UID == 0 || !state.Bundle || !strings.Contains(state.Options, "node-tracing.cjs") {
			t.Fatalf("app sees %+v", state)
		}
		first := fmt.Sprintf("%032x", 0xa11ce)
		tracingBundleRequest(t, inst, first)
		spans.wait(t, name, first)

		snap := &Snapshot{
			FCVersion:  os.Getenv("FAAS_TEST_FC_VERSION"),
			StorageKey: "snap/trace/mem", VMStateStorageKey: "snap/trace/vmstate",
			VMStatePath: filepath.Join(t.TempDir(), "vmstate"),
		}
		if _, err := rig.m.Park(ctx, name, SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}); err != nil {
			t.Fatalf("park: %v", err)
		}
		woken, err := rig.m.Wake(ctx, WakeRequest{
			Instance: restored, Plan: "hobby", BaseKey: rig.base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 256, Snapshot: snap,
		})
		if err != nil {
			t.Fatalf("wake: %v", err)
		}
		t.Cleanup(func() { _ = rig.m.Destroy(context.Background(), restored) })
		if woken.Method != WakeRestore {
			t.Fatalf("came up via %s, not a restore: %s", woken.Method, woken.RestoreError)
		}
		second := fmt.Sprintf("%032x", 0xb0b)
		tracingBundleRequest(t, woken, second)
		spans.wait(t, restored, second)
	})

	t.Run("off leaves the app alone", func(t *testing.T) {
		const name = "trace-off"
		inst := rig.boot(t, ctx, ColdBootRequest{Instance: name, LayerKey: rig.layer(t, manifest(nil), files, "")})
		if state := readState(t, inst); state.Bundle || strings.Contains(state.Options, "node-tracing") {
			t.Errorf("tracing is off, but the app sees %+v", state)
		}
		tracingBundleRequest(t, inst, fmt.Sprintf("%032x", 0x0ff))
		time.Sleep(7 * time.Second)
		if got := spans.from(name); len(got) != 0 {
			t.Errorf("sent %d exports", len(got))
		}
	})
}

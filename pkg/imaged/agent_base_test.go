package imaged

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// agentLayerBuilder records each platform layer it publishes, with the
// staging tree's files as they stood at mkfs time.
type agentLayerBuilder struct {
	callCountingBuilder
	published []string
	// markers holds each publication's files under upper/etc/faas as
	// name=content, in name order and joined by ";", by label.
	markers map[string]string
	sizeMB  int
}

func (b *agentLayerBuilder) PublishStagedLayer(ctx context.Context, be storage.StorageBackend, key, staging, label string, sizeMB int) (rootfs.ArtifactIdentity, error) {
	dir := filepath.Join(staging, "upper", "etc", "faas")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return rootfs.ArtifactIdentity{}, fmt.Errorf("layer %s: want a marker, got %v: %w", label, entries, err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return rootfs.ArtifactIdentity{}, err
		}
		files = append(files, entry.Name()+"="+string(content))
	}
	if b.markers == nil {
		b.markers = map[string]string{}
	}
	b.published, b.sizeMB = append(b.published, key), sizeMB
	b.markers[label] = strings.Join(files, ";")
	return rootfs.ArtifactIdentity{Digest: "sha256:layer", Bytes: 4}, be.Put(ctx, key, strings.NewReader("ext4"))
}

// adr: 20261027090010 — an agent-pool imaged stages agent-base with its scan sidecar
// and the platform agent layer, only when the base is configured and pinned.
func TestAgentRunDrivesStageOnlyWhenConfigured(t *testing.T) {
	ctx := context.Background()
	puller := newTwoLayerPuller(t)
	builder := &agentLayerBuilder{}
	hs := newBaseHarness(t, puller, builder)
	var chowned []string
	hs.h.lchown = func(path string, uid, gid int) error {
		if uid != 0 || gid != 0 {
			t.Errorf("chown %s to %d:%d, want root", path, uid, gid)
		}
		chowned = append(chowned, path)
		return nil
	}
	var envMu sync.Mutex
	env := map[string]string{}
	lookup := func(key string) string {
		envMu.Lock()
		defer envMu.Unlock()
		return env[key]
	}
	setEnv := func(key, value string) {
		envMu.Lock()
		defer envMu.Unlock()
		env[key] = value
	}
	if got, err := hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup); err != nil || got != nil || puller.manifestCalls != 0 {
		t.Fatalf("unconfigured agent base staged: %+v, %v", got, err)
	}
	env[AgentBaseRefEnv] = "ghcr.io/poyrazk/agent-base:latest"
	if _, err := hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup); err == nil || puller.manifestCalls != 0 {
		t.Fatal("unpinned agent base fetched an image")
	}
	env[AgentBaseRefEnv] = "ghcr.io/poyrazk/agent-base@sha256:" + strings.Repeat("b", 64)
	if _, err := hs.h.EnsureAgentRunDrives(ctx, "arm64", lookup); err == nil || puller.manifestCalls != 0 {
		t.Fatal("unsupported architecture fetched an image")
	}

	got, err := hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup)
	if err != nil || len(got) != 1 || got[0].Runtime != sched.AgentRunBaseRuntime || got[0].Skipped {
		t.Fatalf("agent base staging = %+v, %v", got, err)
	}
	baseKey := sched.BaseKeyForArch(sched.AgentRunBaseRuntime, "amd64")
	if baseKey != "base/runner-agent-amd64.ext4" {
		t.Fatalf("agent base key = %q", baseKey)
	}
	for _, key := range []string{baseKey, wire.ScanKeyForBaseKey(baseKey), sched.AgentRunLayerKeyForArch("amd64"), storagekey.SandboxLayerForArch("amd64")} {
		rc, err := hs.be.Get(ctx, key)
		if err != nil {
			t.Fatalf("%s not published: %v", key, err)
		}
		_ = rc.Close()
	}
	scan, err := readScanSidecar(ctx, hs.be, wire.ScanKeyForBaseKey(baseKey))
	if err != nil || !strings.Contains(scan.Image, "agent-base@sha256:") {
		t.Fatalf("scan sidecar = %+v, %v; want it to name the pinned agent base", scan, err)
	}
	// adr: 20261027090013 — sessions get a layer of their own, since guest-init
	// takes exactly one mode marker.
	if builder.markers["agent-layer"] != "agent.json="+agentManifestJSON || builder.markers["sandbox-layer"] != "sandbox.json="+sandboxManifestJSON ||
		builder.sizeMB != agentLayerMB {
		t.Fatalf("layer markers %q size %d", builder.markers, builder.sizeMB)
	}
	if len(chowned) != 8 || !strings.HasSuffix(chowned[3], filepath.Join("upper", "etc", "faas", "agent.json")) ||
		!strings.HasSuffix(chowned[7], filepath.Join("upper", "etc", "faas", "sandbox.json")) {
		t.Fatalf("chowned %q, want upper, etc, faas and the marker of each layer", chowned)
	}

	got, err = hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup)
	if err != nil || len(got) != 1 || !got[0].Skipped || len(builder.published) != 2 {
		t.Fatalf("restage = %+v, %v with %d layer publications; want both reused", got, err, len(builder.published))
	}

	// adr: 20261128180407 amendment 2 — the Ubuntu sandbox base stages beside
	// the agent base, through the same digest-pinned path.
	// It is optional: a base that cannot stage leaves the agent drives
	// staged and imaged running, and a background retry stages it once it
	// can.
	ubuntuKey := storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64")
	hs.h.sandboxBaseRetryFirst = 10 * time.Millisecond
	retryCtx, cancelRetry := context.WithCancel(ctx)
	defer cancelRetry()
	setEnv(SandboxUbuntuBaseRefEnv, "ghcr.io/poyrazk/sandbox-ubuntu:latest")
	if got, err := hs.h.EnsureAgentRunDrives(retryCtx, "amd64", lookup); err != nil || len(got) != 1 || got[0].Runtime != storagekey.AgentRunBaseRuntime {
		t.Fatalf("an unpinned Ubuntu base = %+v, %v; want it skipped beside the agent base", got, err)
	}
	if _, err := hs.be.Get(ctx, ubuntuKey); err == nil {
		t.Fatal("an unpinned Ubuntu base staged")
	}
	setEnv(SandboxUbuntuBaseRefEnv, "ghcr.io/poyrazk/sandbox-ubuntu@sha256:"+strings.Repeat("d", 64))
	deadline := time.Now().Add(10 * time.Second)
	for {
		rc, err := hs.be.Get(ctx, ubuntuKey)
		if err == nil {
			_ = rc.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the retry never staged the Ubuntu base")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelRetry()
	got, err = hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup)
	if err != nil || len(got) != 2 || got[1].Runtime != storagekey.SandboxUbuntuBaseRuntime {
		t.Fatalf("ubuntu base staging = %+v, %v", got, err)
	}
	for _, key := range []string{ubuntuKey, wire.ScanKeyForBaseKey(ubuntuKey)} {
		rc, err := hs.be.Get(ctx, key)
		if err != nil {
			t.Fatalf("%s not published: %v", key, err)
		}
		_ = rc.Close()
	}

	// adr: 20261124075005 amendment 2 — the desktop base stages the same
	// way, after the Ubuntu one.
	desktopKey := storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	setEnv(SandboxDesktopBaseRefEnv, "ghcr.io/poyrazk/sandbox-desktop@sha256:"+strings.Repeat("e", 64))
	got, err = hs.h.EnsureAgentRunDrives(ctx, "amd64", lookup)
	if err != nil || len(got) != 3 || got[2].Runtime != storagekey.SandboxDesktopBaseRuntime {
		t.Fatalf("desktop base staging = %+v, %v", got, err)
	}
	for _, key := range []string{desktopKey, wire.ScanKeyForBaseKey(desktopKey)} {
		rc, err := hs.be.Get(ctx, key)
		if err != nil {
			t.Fatalf("%s not published: %v", key, err)
		}
		_ = rc.Close()
	}
}

// adr: 20261027090010 — a builder that cannot publish platform layers fails the
// staging instead of leaving agent runs without drive1.
func TestAgentRunDrivesNeedALayerPublisher(t *testing.T) {
	hs := newBaseHarness(t, newTwoLayerPuller(t), &callCountingBuilder{})
	hs.h.lchown = func(string, int, int) error { return nil }
	env := map[string]string{AgentBaseRefEnv: "ghcr.io/poyrazk/agent-base@sha256:" + strings.Repeat("c", 64)}
	if _, err := hs.h.EnsureAgentRunDrives(context.Background(), "amd64", func(key string) string { return env[key] }); err == nil {
		t.Fatal("agent drives staged without a layer publisher")
	}
}

type scanSidecarImage struct {
	Image string `json:"image"`
}

func readScanSidecar(ctx context.Context, be storage.StorageBackend, key string) (scanSidecarImage, error) {
	var out scanSidecarImage
	rc, err := be.Get(ctx, key)
	if err != nil {
		return out, err
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(rc)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(body, &out)
}

// adr: 20261027090013 — only the agent and Ubuntu sandbox bases restore
// setuid on sudo; every other base, and any key that merely starts like
// theirs, gets none.
func TestBaseSetuidPaths(t *testing.T) {
	tests := []struct {
		key  string
		want []string
	}{
		{key: storagekey.BaseForArch(storagekey.AgentRunBaseRuntime, "amd64"), want: []string{"/usr/bin/sudo"}},
		{key: storagekey.BaseForArch(storagekey.AgentRunBaseRuntime, "arm64"), want: []string{"/usr/bin/sudo"}},
		{key: storagekey.BaseForArch("node22", "amd64")},
		{key: storagekey.BaseForArch("", "amd64")},
		{key: storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64"), want: []string{"/usr/bin/sudo"}},
		{key: storagekey.BaseForArch(storagekey.AgentRunBaseRuntime, "amd64") + ".digest"},
		{key: strings.TrimSuffix(storagekey.BaseForArch(storagekey.AgentRunBaseRuntime, "amd64"), "amd64.ext4") + "x/y.ext4"},
	}
	for _, tc := range tests {
		got := baseSetuidPaths(tc.key)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("baseSetuidPaths(%q) = %v, want %v", tc.key, got, tc.want)
		}
	}
}

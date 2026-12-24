package imaged

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// AgentBaseRefEnv names the digest-pinned linux/amd64 agent-base image
// (images/agent-base.Dockerfile) an agent-pool imaged stages (ADR-20261027090010 §2).
const AgentBaseRefEnv = "FAAS_AGENT_BASE_REF"

// SandboxUbuntuBaseRefEnv names the digest-pinned linux/amd64 Ubuntu sandbox
// image (images/sandbox-ubuntu.Dockerfile) an agent-pool imaged stages as a
// second drive0 beside the agent base, for preset ubuntu sessions
// (ADR-20261128180407 amendment 2). Unset stages nothing.
const SandboxUbuntuBaseRefEnv = "FAAS_SANDBOX_UBUNTU_BASE_REF"

// SandboxDesktopBaseRefEnv names the digest-pinned linux/amd64 sandbox
// desktop image (images/sandbox-desktop.Dockerfile) an agent-pool imaged
// stages as a drive0 beside the agent base, for preset desktop sessions
// (ADR-20261124075005 amendment 2). Unset stages nothing.
const SandboxDesktopBaseRefEnv = "FAAS_SANDBOX_DESKTOP_BASE_REF"

const (
	agentLayerLabel = "agent-layer"
	// agentLayerMB sizes drive1. The marker is its only file; the rest is the
	// run's scratch (the checkout's tree and outputs) until runs get a
	// plan-sized scratch drive (ADR-20261027090010 §3).
	agentLayerMB = 512
	// agentManifestJSON selects guest-init's agent mode (guest/init/agent_run.go).
	agentManifestJSON = `{"kind":"agent","version":1}`
	// sandboxLayerLabel and sandboxManifestJSON are the sandbox session
	// layer's (guest/init/sandbox.go, ADR-20261027090013 §2). Its workspace
	// lives on drive1 until sessions get a scratch drive.
	sandboxLayerLabel   = "sandbox-layer"
	sandboxManifestJSON = `{"kind":"sandbox","version":1}`
)

// platformLayer is one platform drive1: platform files under
// upper/etc/faas, the first of them guest-init's mode marker.
type platformLayer struct {
	key, label string
	files      []platformFile
	sizeMB     int
}

// platformFile is one file of a platform layer, under upper/etc/faas.
type platformFile struct {
	name, content string
}

func agentRunLayer(arch string) platformLayer {
	return platformLayer{key: storagekey.AgentRunLayerForArch(arch), label: agentLayerLabel,
		files: []platformFile{{name: "agent.json", content: agentManifestJSON}}, sizeMB: agentLayerMB}
}

func sandboxLayer(arch string) platformLayer {
	return platformLayer{key: storagekey.SandboxLayerForArch(arch), label: sandboxLayerLabel,
		files: []platformFile{{name: "sandbox.json", content: sandboxManifestJSON}}, sizeMB: agentLayerMB}
}

// stagedLayerPublisher is implemented by *rootfs.Builder.
type stagedLayerPublisher interface {
	PublishStagedLayer(ctx context.Context, be storage.StorageBackend, key, staging, label string, sizeMB int) (rootfs.ArtifactIdentity, error)
}

var _ stagedLayerPublisher = (*rootfs.Builder)(nil)

// EnsureAgentRunDrives stages the agent run drives when AgentBaseRefEnv is
// set: drive0 through the digest-verified base path, which installs this
// release's guest-init and writes the Grype scan sidecar vmmd's admission
// gate reads (issue #299), then the platform agent and sandbox layers. Unset stages
// nothing, so nodes outside the agent pool carry no agent residency.
func (h *Handler) EnsureAgentRunDrives(ctx context.Context, arch string, envLookup func(string) string) ([]EnsureBasesResult, error) {
	if envLookup == nil {
		return nil, errors.New("imaged: agent base environment lookup is required")
	}
	ref := strings.TrimSpace(envLookup(AgentBaseRefEnv))
	if ref == "" {
		return nil, nil
	}
	if arch != "amd64" {
		return nil, errors.New("imaged: the agent base image requires amd64")
	}
	refs := []RuntimeBaseRef{{Runtime: storagekey.AgentRunBaseRuntime, Ref: ref, EnvOverride: AgentBaseRefEnv}}
	var bases []EnsureBasesResult
	err := h.RetryStaleBase(ctx, storagekey.AgentRunBaseRuntime, func() (err error) {
		bases, err = h.EnsureBases(ctx, arch, refs, envLookup)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, layer := range []platformLayer{agentRunLayer(arch), sandboxLayer(arch)} {
		if err := h.ensurePlatformLayer(ctx, layer); err != nil {
			return nil, err
		}
	}
	for _, base := range optionalSandboxBases {
		if got := h.ensureSandboxBase(ctx, arch, base, envLookup); got != nil {
			bases = append(bases, *got)
		}
	}
	return bases, nil
}

// Retry backoff of a failed optional sandbox base staging: it doubles from
// the first wait to the last.
const (
	sandboxBaseRetryFirst = 30 * time.Second
	sandboxBaseRetryMax   = 10 * time.Minute
)

// optionalSandboxBase is a platform drive0 beside the agent base that only
// its own preset sessions boot.
type optionalSandboxBase struct {
	name, runtime, env string
}

// optionalSandboxBases are staged in this order: the Ubuntu computer
// (ADR-20261128180407 amendment 2) and the desktop (ADR-20261124075005
// amendment 2).
var optionalSandboxBases = []optionalSandboxBase{
	{name: "Ubuntu", runtime: storagekey.SandboxUbuntuBaseRuntime, env: SandboxUbuntuBaseRefEnv},
	{name: "desktop", runtime: storagekey.SandboxDesktopBaseRuntime, env: SandboxDesktopBaseRefEnv},
}

// ensureSandboxBase stages an optional sandbox base when its env is set,
// through the same digest-verified path: guest-init as PID 1 and the scan
// sidecar vmmd's admission gate reads. A failure is logged and leaves agent
// runs and every other session their drives, since only its preset sessions
// boot it, and staging is retried in the background with backoff until it
// succeeds or ctx ends.
func (h *Handler) ensureSandboxBase(ctx context.Context, arch string, base optionalSandboxBase, envLookup func(string) string) *EnsureBasesResult {
	if strings.TrimSpace(envLookup(base.env)) == "" {
		return nil
	}
	got, err := h.stageSandboxBase(ctx, arch, base, envLookup)
	if err == nil {
		return got
	}
	h.log.Error("imaged: a sandbox base was not staged; its preset sessions cannot boot on this node until a retry stages it",
		"base", base.name, "env", base.env, "err", err)
	go h.retrySandboxBase(ctx, arch, base, envLookup)
	return nil
}

func (h *Handler) stageSandboxBase(ctx context.Context, arch string, base optionalSandboxBase, envLookup func(string) string) (*EnsureBasesResult, error) {
	ref := strings.TrimSpace(envLookup(base.env))
	got, err := h.EnsureBases(ctx, arch, []RuntimeBaseRef{{Runtime: base.runtime, Ref: ref, EnvOverride: base.env}}, envLookup)
	switch {
	case err != nil:
		return nil, err
	case len(got) != 1:
		return nil, fmt.Errorf("imaged: %s sandbox base staging returned %d results", base.name, len(got))
	}
	return &got[0], nil
}

// retrySandboxBase stages an optional base again with backoff until it
// succeeds or ctx ends.
func (h *Handler) retrySandboxBase(ctx context.Context, arch string, base optionalSandboxBase, envLookup func(string) string) {
	wait := h.sandboxBaseRetryFirst
	if wait <= 0 {
		wait = sandboxBaseRetryFirst
	}
	for attempt := 1; ; attempt++ {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		got, err := h.stageSandboxBase(ctx, arch, base, envLookup)
		if err == nil {
			h.log.Info("imaged: a sandbox base is staged", "base", base.name, "attempt", attempt, "digest", got.ConfigDigest)
			return
		}
		h.log.Warn("imaged: sandbox base staging failed again", "base", base.name, "attempt", attempt, "err", err)
		wait = min(2*wait, sandboxBaseRetryMax)
	}
}

// ensurePlatformLayer publishes a platform layer unless it is already there.
// Its content is fixed by the key's version, so an existing publication is
// current.
func (h *Handler) ensurePlatformLayer(ctx context.Context, layer platformLayer) error {
	key := layer.key
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	exists, supported, err := storage.Exists(ctx, be, key)
	if err != nil {
		return fmt.Errorf("imaged: check %s %s: %w", layer.label, key, err)
	}
	if !supported {
		if rc, getErr := be.Get(ctx, key); getErr == nil {
			_ = rc.Close()
			exists = true
		}
	}
	if exists {
		return nil
	}
	publisher, ok := h.builder.(stagedLayerPublisher)
	if !ok {
		return errors.New("imaged: the layer builder cannot publish platform layers")
	}
	staging, err := rootfs.MkdirBaseStaging()
	if err != nil {
		return fmt.Errorf("imaged: %s staging: %w", layer.label, err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	lchown := h.lchown
	if lchown == nil {
		lchown = os.Lchown
	}
	if err := writePlatformLayerTree(staging, layer, lchown); err != nil {
		return err
	}
	identity, err := publisher.PublishStagedLayer(ctx, be, key, staging, layer.label, layer.sizeMB)
	if err != nil {
		return fmt.Errorf("imaged: publish %s %s: %w", layer.label, key, err)
	}
	h.log.Info("imaged platform layer published", "label", layer.label, "key", key, "digest", identity.Digest, "bytes", identity.Bytes)
	return nil
}

// writePlatformLayerTree lays out drive1 as guest-init's overlay expects:
// upper/etc/faas/<file>, root-owned like the base's /etc it overlays.
// imaged runs unprivileged with CAP_CHOWN, as tar ownership already needs.
func writePlatformLayerTree(staging string, layer platformLayer, lchown func(string, int, int) error) error {
	if len(layer.files) == 0 {
		return fmt.Errorf("imaged: %s has no files", layer.label)
	}
	upper := filepath.Join(staging, "upper")
	dirs := []string{upper, filepath.Join(upper, "etc"), filepath.Join(upper, "etc", "faas")}
	for _, dir := range dirs {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return fmt.Errorf("imaged: %s %s: %w", layer.label, dir, err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			return fmt.Errorf("imaged: %s mode %s: %w", layer.label, dir, err)
		}
	}
	paths := append([]string(nil), dirs...)
	for _, file := range layer.files {
		path := filepath.Join(dirs[2], file.name)
		if err := os.WriteFile(path, []byte(file.content), 0o644); err != nil {
			return fmt.Errorf("imaged: %s %s: %w", layer.label, file.name, err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			return fmt.Errorf("imaged: %s %s mode: %w", layer.label, file.name, err)
		}
		paths = append(paths, path)
	}
	for _, path := range paths {
		if err := lchown(path, 0, 0); err != nil {
			return fmt.Errorf("imaged: %s ownership %s: %w", layer.label, path, err)
		}
	}
	return nil
}

// sandboxBaseSetuidPaths are the binaries whose setuid bit the agent and
// Ubuntu sandbox base builds restore (rootfs.BaseBuildInput.SetuidPaths).
// Both images install sudo so app has passwordless root inside its own VM
// (ADR-20261027090013 §10).
var sandboxBaseSetuidPaths = []string{"/usr/bin/sudo"}

// baseSetuidPaths names the setuid binaries of the base staged at baseKey:
// sudo for the agent and Ubuntu sandbox bases on any arch, none for every
// other base. Customer images never reach this path, so their setuid bits
// stay stripped.
func baseSetuidPaths(baseKey string) []string {
	for _, runtime := range []string{storagekey.AgentRunBaseRuntime, storagekey.SandboxUbuntuBaseRuntime} {
		prefix := strings.TrimSuffix(storagekey.BaseForArch(runtime, "-"), "-.ext4")
		arch, ok := strings.CutPrefix(baseKey, prefix)
		if ok && strings.HasSuffix(arch, ".ext4") && !strings.Contains(arch, "/") {
			return slices.Clone(sandboxBaseSetuidPaths)
		}
	}
	return nil
}

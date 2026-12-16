package main

// adr: 171 — amendment 1: code runs resolve their release artifacts from the
// base producer catalog instead of hand-set per-runtime pins.

import (
	"context"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// executionKernelDigestEnv names the release kernel's sha256 (the manifest's
// release.kernel_digest). Setting it switches standard-profile runtimes to the
// catalog: without it, or when a runtime still has FAAS_EXECUTION_<RUNTIME>_*
// pins, the pinned path stays authoritative.
const executionKernelDigestEnv = "FAAS_EXECUTION_KERNEL_DIGEST"

type currentBaseProducers interface {
	GetCurrentBaseImageProducer(context.Context, string) (state.BaseImageProducer, error)
}

// executionArtifactCatalog resolves a standard-profile runtime from what the
// release already published: imaged's current runner base for the runtime
// (its bytes digest and the guest-init it embeds), the node's Firecracker
// kernel and the platform marker layer imaged publishes beside the bases.
// Execution wake boots the node's own kernel, so the kernel key is the
// version alias jobs use; the digest only pins snapshot identity.
type executionArtifactCatalog struct {
	producers    currentBaseProducers
	fcVersion    string
	kernelDigest string
	arch         string
	getenv       func(string) string
	pinned       func(context.Context, api.ExecutionRuntime, api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error)
}

func newExecutionArtifactCatalog(producers currentBaseProducers, fcVersion string, getenv func(string) string, pinned func(context.Context, api.ExecutionRuntime, api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error)) (*executionArtifactCatalog, error) {
	raw := strings.TrimSpace(getenv(executionKernelDigestEnv))
	digest := ""
	if raw != "" {
		digest = strings.TrimPrefix(strings.ToLower(raw), "sha256:")
		if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 {
			return nil, fmt.Errorf("schedd: %s must be a 64-hex sha256 (got %q)", executionKernelDigestEnv, raw)
		}
	}
	return &executionArtifactCatalog{producers: producers, fcVersion: strings.TrimSpace(fcVersion), kernelDigest: digest, arch: runtime.GOARCH, getenv: getenv, pinned: pinned}, nil
}

func (c *executionArtifactCatalog) resolve(ctx context.Context, rt api.ExecutionRuntime, shape api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error) {
	if c.kernelDigest == "" || shape.Profile.Normalized() != api.ExecutionProfileStandard || c.runtimePinned(rt) {
		return c.pinned(ctx, rt, shape)
	}
	if err := ctx.Err(); err != nil {
		return sched.ExecutionRuntimeArtifacts{}, err
	}
	if err := shape.Profile.Validate(rt); err != nil {
		return sched.ExecutionRuntimeArtifacts{}, err
	}
	if !rt.Valid() {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: runtime %q", sched.ErrExecutionRuntimeArtifactsUnavailable, rt)
	}
	if c.fcVersion == "" {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: firecracker version unknown", sched.ErrExecutionRuntimeArtifactsUnavailable)
	}
	baseKey := storagekey.BaseForArch(string(rt), c.arch)
	producer, err := c.producers.GetCurrentBaseImageProducer(ctx, baseKey)
	if err != nil {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: %s has no current producer: %w", sched.ErrExecutionRuntimeArtifactsUnavailable, baseKey, err)
	}
	baseDigest, ok := bareSHA256(producer.Input.Artifact.Digest)
	executor, executorOK := bareSHA256(producer.Input.GuestInitDigest)
	if !ok || !executorOK || producer.Input.Artifact.StorageKey != baseKey {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: %s producer lacks base or guest-init digest", sched.ErrExecutionRuntimeArtifactsUnavailable, baseKey)
	}
	return sched.ExecutionRuntimeArtifacts{
		Profile:             api.ExecutionProfileStandard,
		Architecture:        c.arch,
		KernelDigest:        c.kernelDigest,
		GuestExecutorDigest: executor,
		BaseImageDigest:     baseDigest,
		KernelKey:           storagekey.Kernel(c.fcVersion),
		BaseKey:             baseKey,
		LayerKey:            storagekey.ExecutionMarkerLayer(string(rt)),
		FCVersion:           c.fcVersion,
	}, nil
}

// runtimePinned keeps an operator's explicit per-runtime release pin (and the
// acceptance harness, which pins every field) authoritative over the catalog.
func (c *executionArtifactCatalog) runtimePinned(rt api.ExecutionRuntime) bool {
	prefix := "FAAS_EXECUTION_" + strings.ToUpper(string(rt)) + "_"
	for _, field := range []string{"ARCH", "KERNEL_DIGEST", "EXECUTOR_DIGEST", "BASE_DIGEST", "KERNEL_KEY", "BASE_KEY", "LAYER_KEY", "FC_VERSION"} {
		if strings.TrimSpace(c.getenv(prefix+field)) != "" {
			return true
		}
	}
	return false
}

func bareSHA256(value string) (string, bool) {
	v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "sha256:")
	if _, err := hex.DecodeString(v); err != nil || len(v) != 64 {
		return "", false
	}
	return v, true
}

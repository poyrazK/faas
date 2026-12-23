package main

// adr: 171 — amendment 1: code runs resolve their release artifacts from the
// base producer catalog instead of hand-set per-runtime pins.

import (
	"context"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// executionKernelDigestEnv names the release kernel's sha256 (the manifest's
// release.kernel_digest). Setting it switches runtimes and dependency profiles to the
// catalog: without it, or when a runtime still has FAAS_EXECUTION_<RUNTIME>_*
// pins, the pinned path stays authoritative.
const executionKernelDigestEnv = "FAAS_EXECUTION_KERNEL_DIGEST"

type currentBaseProducers interface {
	GetCurrentBaseImageProducer(context.Context, string) (state.BaseImageProducer, error)
}

// executionArtifactCatalog resolves a runtime or dependency profile from what the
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

	// nodeBases names the base this node's vmmd boots (ADR-171 amendment 7);
	// nil keeps the fleet-wide current producer.
	nodeBases  nodeExecutionBases
	nodeID     string
	now        func() time.Time
	nodeBaseMu sync.Mutex
	nodeBase   map[string]cachedNodeExecutionBase
}

// nodeExecutionBases is the vmmd router's DescribeExecutionBase.
type nodeExecutionBases interface {
	DescribeExecutionBase(ctx context.Context, nodeID, baseKey string) (sched.ExecutionBase, error)
}

// nodeExecutionBaseTTL bounds how long one answer from vmmd keys this node's
// templates and claims. A release replaces vmmd, so the base it boots changes
// at most once per rollout; the TTL keeps that within a template tick and
// keeps claims off the RPC.
const nodeExecutionBaseTTL = 30 * time.Second

// nodeExecutionBaseTimeout bounds one DescribeExecutionBase call.
const nodeExecutionBaseTimeout = 5 * time.Second

type cachedNodeExecutionBase struct {
	base sched.ExecutionBase
	ok   bool
	at   time.Time
}

// withNodeBases keys standard-profile artifacts by the base nodeID's vmmd
// boots. The fleet-wide current producer names whichever node published
// last; on a fleet whose nodes run different releases it named another
// node's base, every template capture here failed on the backing check and
// every run here cold booted (production, rc.415 beside rc.416, 2026-12-21).
func (c *executionArtifactCatalog) withNodeBases(bases nodeExecutionBases, nodeID string) *executionArtifactCatalog {
	c.nodeBases, c.nodeID = bases, strings.TrimSpace(nodeID)
	return c
}

// describeNodeBase returns this node's base for baseKey, false when vmmd
// cannot name it (an older vmmd, a base not adopted yet). Answers, failures
// included, are kept for nodeExecutionBaseTTL.
func (c *executionArtifactCatalog) describeNodeBase(ctx context.Context, baseKey string) (sched.ExecutionBase, bool) {
	if c.nodeBases == nil || c.nodeID == "" {
		return sched.ExecutionBase{}, false
	}
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	c.nodeBaseMu.Lock()
	defer c.nodeBaseMu.Unlock()
	if hit, ok := c.nodeBase[baseKey]; ok && now().Sub(hit.at) < nodeExecutionBaseTTL {
		return hit.base, hit.ok
	}
	// A claim waits on this call at most once per TTL; vmmd answers from its
	// cache and remembered digests, so a slow answer is treated as no answer.
	describeCtx, cancel := context.WithTimeout(ctx, nodeExecutionBaseTimeout)
	base, err := c.nodeBases.DescribeExecutionBase(describeCtx, c.nodeID, baseKey)
	cancel()
	if ctx.Err() != nil {
		return sched.ExecutionBase{}, false
	}
	digest, digestOK := bareSHA256(base.BaseDigest)
	guest, guestOK := bareSHA256(base.GuestInitDigest)
	hit := cachedNodeExecutionBase{base: sched.ExecutionBase{BaseDigest: digest, GuestInitDigest: guest}, ok: err == nil && digestOK && guestOK, at: now()}
	if c.nodeBase == nil {
		c.nodeBase = map[string]cachedNodeExecutionBase{}
	}
	c.nodeBase[baseKey] = hit
	return hit.base, hit.ok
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
	// artifactName names the profile's base and marker layer: the runtime for
	// the standard profile, the profile itself for a platform-owned
	// dependency profile, whose base imaged stages under its own name.
	profile := shape.Profile.Normalized()
	artifactName := string(rt)
	if profile != api.ExecutionProfileStandard {
		artifactName = string(profile)
	}
	if c.kernelDigest == "" || c.artifactsPinned(rt, profile) {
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
	baseKey := storagekey.BaseForArch(artifactName, c.arch)
	producer, err := c.producers.GetCurrentBaseImageProducer(ctx, baseKey)
	if err != nil {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: %s has no current producer: %w", sched.ErrExecutionRuntimeArtifactsUnavailable, baseKey, err)
	}
	baseDigest, ok := bareSHA256(producer.Input.Artifact.Digest)
	executor, executorOK := bareSHA256(producer.Input.GuestInitDigest)
	if !ok || !executorOK || producer.Input.Artifact.StorageKey != baseKey {
		return sched.ExecutionRuntimeArtifacts{}, fmt.Errorf("%w: %s producer lacks base or guest-init digest", sched.ErrExecutionRuntimeArtifactsUnavailable, baseKey)
	}
	// A run resolved from another node's base never restores from this
	// node's templates; when vmmd cannot say, the producer's identity stands
	// and the run cold boots as before.
	if node, ok := c.describeNodeBase(ctx, baseKey); ok {
		baseDigest, executor = node.BaseDigest, node.GuestInitDigest
	}
	return sched.ExecutionRuntimeArtifacts{
		Profile:             profile,
		Architecture:        c.arch,
		KernelDigest:        c.kernelDigest,
		GuestExecutorDigest: executor,
		BaseImageDigest:     baseDigest,
		KernelKey:           storagekey.Kernel(c.fcVersion),
		BaseKey:             baseKey,
		LayerKey:            storagekey.ExecutionMarkerLayer(artifactName),
		FCVersion:           c.fcVersion,
	}, nil
}

// artifactsPinned keeps an operator's explicit release pin for a runtime or
// profile (and the acceptance harness, which pins every field) authoritative
// over the catalog.
func (c *executionArtifactCatalog) artifactsPinned(rt api.ExecutionRuntime, profile api.ExecutionProfile) bool {
	prefix := "FAAS_EXECUTION_" + strings.ToUpper(string(rt)) + "_"
	if profile != api.ExecutionProfileStandard {
		prefix += strings.ToUpper(strings.ReplaceAll(string(profile), "-", "_")) + "_"
	}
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

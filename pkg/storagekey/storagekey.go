// Package storagekey is the StorageBackend key layout (issue #96, ADR-025
// axis 2) that schedd, vmmd, imaged and builderd agree on: where a base
// image, an app or job layer, a snapshot blob and a kernel live in storage.
// Keys map 1:1 to today's host paths when the production PrefixRouter is
// rooted at /srv/fc with apps/ → /var/lib/faas/apps.
//
// The layout used to live in pkg/sched (paths.go), which made every daemon
// that names a key link the scheduler engine; pkg/sched and pkg/state now
// delegate here. Keep this package a leaf: it must not import the
// scheduler or the store, so a scheduler fix does not change the inputs
// of vmmd, imaged or builderd.
package storagekey

import (
	"crypto/sha256"
	"encoding/hex"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Arch names a base image key can carry.
const (
	ArchAMD64 = "amd64"
	ArchARM64 = "arm64"
)

// ParentBaseRuntime is the synthetic runtime name of the shared
// debian:12-slim parent ext4 every child runtime (node22, node24,
// python312, python313) layers on top of (ADR-053). vmmd's
// MountParentExt4ReadOnly allow-list and imaged's staging share this
// spelling. Keep in sync with pkg/imaged's BaseRefDebianParent constant.
const ParentBaseRuntime = "base-debian-parent"

// AgentRunBaseRuntime is the agent base's name in the runtime base key
// space: imaged stages images/agent-base at BaseForArch(AgentRunBaseRuntime,
// arch), with the scan sidecar vmmd's admission gate reads (issue #299).
const AgentRunBaseRuntime = "agent"

// SandboxUbuntuBaseRuntime is the Ubuntu sandbox computer's name in the
// runtime base key space: an agent-pool imaged stages
// images/sandbox-ubuntu at BaseForArch(SandboxUbuntuBaseRuntime, arch), and
// preset sessions with base "ubuntu" boot it as drive0
// (ADR-20261128180407 amendment 2).
const SandboxUbuntuBaseRuntime = "sandbox-ubuntu"

// SandboxDesktopBaseRuntime is the sandbox desktop's name in the runtime
// base key space: an agent-pool imaged stages images/sandbox-desktop at
// BaseForArch(SandboxDesktopBaseRuntime, arch), and preset desktop sessions
// boot it as drive0 (ADR-20261124075005 amendment 2).
const SandboxDesktopBaseRuntime = "sandbox-desktop"

// SandboxBaseRuntimes maps the platform bases a preset session may name to
// their runtime in the base key space.
var SandboxBaseRuntimes = map[string]string{"ubuntu": SandboxUbuntuBaseRuntime, "desktop": SandboxDesktopBaseRuntime}

// IsSandboxDesktopBase reports whether key is the sandbox desktop's drive0
// for some arch: the one base whose preset sessions run start and ready
// commands of their own (ADR-20261124075005 amendment 2).
func IsSandboxDesktopBase(key string) bool {
	for _, arch := range []string{"amd64", "arm64"} {
		if key == BaseForArch(SandboxDesktopBaseRuntime, arch) {
			return true
		}
	}
	return false
}

// AgentRunLayerForArch is where imaged publishes the platform agent layer,
// drive1 holding only the agent marker (ADR-20261027090010 §2). The version
// names the layer's content; a new layout takes a new key.
func AgentRunLayerForArch(arch string) string {
	return "base/agent-layer-v1-" + arch + ".ext4"
}

// SandboxLayerForArch is where imaged publishes the platform sandbox layer,
// drive1 holding only the sandbox marker (ADR-20261027090013 §2). guest-init
// takes exactly one mode marker, so sessions cannot share the agent layer.
func SandboxLayerForArch(arch string) string {
	return "base/sandbox-layer-v1-" + arch + ".ext4"
}

// PostgresDatabaseTaskLayerForArch is where imaged publishes the platform
// database task layer: drive1 holding only guest-init's app task marker and
// a placeholder app manifest, with no customer code (ADR-20261204214006 §5).
func PostgresDatabaseTaskLayerForArch(arch string) string {
	return "base/postgres-database-task-layer-v1-" + arch + ".ext4"
}

// AppLayer is the key of a per-app drive1 ext4 layer:
// apps/<slug>/<deploymentID>.ext4.
func AppLayer(slug, deploymentID string) string {
	return "apps/" + slug + "/" + deploymentID + ".ext4"
}

// AppBuildImage is the key of the OCI image archive a build keeps for the
// services that read it as a service:<name> context (ADR-20261209221722):
// apps/<slug>/<deploymentID>.oci.tar, beside the app layer.
func AppBuildImage(slug, deploymentID string) string {
	return "apps/" + slug + "/" + deploymentID + ".oci.tar"
}

// AppSidecarLayer is the key of one sidecar's ext4 layer (issue #463 /
// ADR-069), next to the app layer: apps/<slug>/<deploymentID>-<name>.ext4.
// Sidecar names are validated to a portable charset without slashes
// (api.Sidecar.Validate), so embedding one is safe.
func AppSidecarLayer(slug, deploymentID, sidecarName string) string {
	return "apps/" + slug + "/" + deploymentID + "-" + sidecarName + ".ext4"
}

// Layer is the legacy key of a deployment's drive1 layer, for rows that
// predate deployments.rootfs_key: layers/<deploymentID>.ext4.
func Layer(deploymentID string) string {
	return "layers/" + deploymentID + ".ext4"
}

// ExecutionMarkerLayer is the platform drive1 of a standard-profile code run
// (ADR-171): layers/run-<runtime>.ext4, holding only the execution marker
// that tells guest-init to serve the one-shot executor. imaged publishes it.
func ExecutionMarkerLayer(runtime string) string {
	return "layers/run-" + runtime + ".ext4"
}

// JobLayer is the key of a materialized job image: jobs/<jobID>.ext4.
func JobLayer(jobID string) string {
	return "jobs/" + jobID + ".ext4"
}

// JobLayerAttempt is the immutable key of one job image build attempt. The
// artifact ID is a UUID minted by imaged, so an expired worker can never
// overwrite or delete a later attempt's object. The key stays flat to
// preserve the OCI backend's jobs/<tag>.ext4 layout.
func JobLayerAttempt(jobID, artifactID string) string {
	return "jobs/" + jobID + "__" + artifactID + ".ext4"
}

// IsJobLayer reports whether key is a materialized job image's key,
// JobLayer or JobLayerAttempt with UUID IDs: the only artifacts vmmd boots
// as a seller-image sandbox session's drive1 (ADR-20261027090013).
func IsJobLayer(key string) bool {
	name, ok := strings.CutPrefix(key, "jobs/")
	if !ok {
		return false
	}
	if name, ok = strings.CutSuffix(name, ".ext4"); !ok {
		return false
	}
	job, artifact, attempt := strings.Cut(name, "__")
	return canonicalUUID(job) && (!attempt || canonicalUUID(artifact))
}

// JobLayerJobID returns the job a JobLayer or JobLayerAttempt key belongs
// to.
func JobLayerJobID(key string) (string, bool) {
	if !IsJobLayer(key) {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(key, "jobs/"), ".ext4")
	job, _, _ := strings.Cut(name, "__")
	return job, true
}

// sharedImagePrefix starts every shared image copy's key. It is not a UUID,
// so no rule that reads a job ID out of a jobs/ key mistakes a copy for a
// job's own artifact.
const sharedImagePrefix = "jobs/shared-"

// SharedImageLayer is the key of a prepared public image that several
// accounts' runner jobs share (ADR-20261225133000): jobs/shared-<id>.ext4.
func SharedImageLayer(id string) string {
	return sharedImagePrefix + id + ".ext4"
}

// SharedImageLayerID returns the ID of a SharedImageLayer key.
func SharedImageLayerID(key string) (string, bool) {
	name, ok := strings.CutPrefix(key, sharedImagePrefix)
	if !ok {
		return "", false
	}
	id, ok := strings.CutSuffix(name, ".ext4")
	if !ok || !canonicalUUID(id) {
		return "", false
	}
	return id, true
}

// IsSharedImageLayer reports whether key is a SharedImageLayer key.
func IsSharedImageLayer(key string) bool {
	_, ok := SharedImageLayerID(key)
	return ok
}

// IsSandboxTemplateLayer reports whether key is a sandbox template build's
// full-rootfs artifact, AppLayer of a template build app
// (api.IsSandboxTemplateAppSlug) and a UUID deployment
// (ADR-20261027090013).
func IsSandboxTemplateLayer(key string) bool {
	rest, ok := strings.CutPrefix(key, "apps/")
	if !ok {
		return false
	}
	slug, file, ok := strings.Cut(rest, "/")
	if !ok || !api.IsSandboxTemplateAppSlug(slug) {
		return false
	}
	dep, ok := strings.CutSuffix(file, ".ext4")
	return ok && canonicalUUID(dep)
}

// canonicalUUID reports whether s is a lowercase hyphenated UUID.
func canonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case '0' <= c && c <= '9', 'a' <= c && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// SnapshotMem is the key of a deployment's snapshot memory blob (the RAM
// state at Pause): snap/<deploymentID>/mem. It is the
// snapshots.storage_key value.
func SnapshotMem(deploymentID string) string {
	return "snap/" + deploymentID + "/mem"
}

// SnapshotVMState is the key of a deployment's Firecracker vmstate blob:
// snap/<deploymentID>/vmstate.
func SnapshotVMState(deploymentID string) string {
	return "snap/" + deploymentID + "/vmstate"
}

// SnapshotWarmMem is the key of a deployment's warm-tier snapshot memory
// blob (issue #470), under its own /warm/ segment so the per-tier GC can
// address both warm blobs with one prefix: snap/<deploymentID>/warm/mem.
func SnapshotWarmMem(deploymentID string) string {
	return "snap/" + deploymentID + "/warm/mem"
}

// SnapshotWarmVMState is the warm-tier sibling of SnapshotVMState.
func SnapshotWarmVMState(deploymentID string) string {
	return "snap/" + deploymentID + "/warm/vmstate"
}

// BaseForArch is the key of a runtime's shared drive0 base ext4, per arch
// (issue #197 B3.3): the initramfs, kernel modules and userland do not
// cross arches.
//
//   - runtime == "": base/base-<arch>.ext4
//   - runtime != "": base/runner-<runtime>-<arch>.ext4
//
// A runtime that shares another runtime's base (binary → go124, ADR-987)
// resolves to that base's key. An upstream base (ADR-20261205152258) is
// base/<runtime>-<arch>.ext4: its id already names the image and digest, and
// it must not match the runner-* rules that key on the runtime name.
func BaseForArch(runtime, arch string) string {
	if runtime == "" {
		return "base/base-" + arch + ".ext4"
	}
	if api.IsUpstreamBaseRuntime(runtime) {
		return "base/" + runtime + "-" + arch + ".ext4"
	}
	return "base/runner-" + api.FunctionBaseRuntime(runtime) + "-" + arch + ".ext4"
}

// UpstreamBaseIndexPrefix holds imaged's index of upstream base digests
// (ADR-20261205152258): one JSON object per catalog entry and linux/amd64
// manifest digest, base/index/upstream/<name>/<hex>.json. It is a hint for
// matching; staging re-resolves and verifies the digest it names.
const UpstreamBaseIndexPrefix = "base/index/upstream/"

// UpstreamBaseIndexEntry is the index object of catalog entry name at the
// manifest digest hex (64 lowercase hex characters).
func UpstreamBaseIndexEntry(name, digestHex string) string {
	return UpstreamBaseIndexPrefix + name + "/" + digestHex + ".json"
}

// UpstreamBaseKeyPrefix starts every staged upstream base ext4 and sidecar.
const UpstreamBaseKeyPrefix = "base/" + api.UpstreamBaseRuntimePrefix

// BaseGenerationsPrefix holds every generation-addressed runtime base in
// shared storage (ADR-20261026181418).
const BaseGenerationsPrefix = "base/generations/"

// BaseGeneration is the shared-storage key of one generation of the runtime
// base a node boots as baseKey (ADR-20261026181418):
// base/generations/<sha256(generation)>/<baseKey without "base/">. The
// generation is the exact image ref a release configures, so two releases
// that configure different refs publish to different keys, and neither can
// overwrite the bytes, digest or scan the other boots. Its sidecars follow
// the logical key's naming: <key>.digest, <key>.content and
// wire.ScanKeyForBaseKey(<key>).
func BaseGeneration(baseKey, generation string) string {
	sum := sha256.Sum256([]byte(generation))
	return BaseGenerationsPrefix + hex.EncodeToString(sum[:]) + "/" + strings.TrimPrefix(baseKey, "base/")
}

// Base is BaseForArch for this host's arch, for single-box callers.
func Base(runtime string) string {
	return BaseForArch(runtime, goruntime.GOARCH)
}

// BaseDigestForArch is the key of the config-digest sidecar next to a base
// ext4, the check on whether the staged base needs re-pulling. Same per-arch
// partition as BaseForArch, so a fresh arm64 install cannot remove an
// amd64 sidecar in a shared storage root.
func BaseDigestForArch(runtime, arch string) string {
	return BaseForArch(runtime, arch) + ".digest"
}

// BaseDigest is BaseDigestForArch for this host's arch.
func BaseDigest(runtime string) string {
	return BaseDigestForArch(runtime, goruntime.GOARCH)
}

// Kernel is the key of the Firecracker kernel artifact pinned to a
// Firecracker version. vmmd fetches it on the first boot of the version.
func Kernel(fcVersion string) string {
	return "kernel/" + fcVersion
}

// KernelForDigest is the content-addressed key of a Firecracker kernel:
// kernel/<fcVersion>-<sha256 hex> (ADR-20261112030000 amendment 1). A kernel
// key holds one immutable object, so a kernel whose bytes change under the
// same Firecracker version needs its own key. One path segment keeps the key
// a valid OCI tag (71 characters for a 64-hex digest). The digest may carry a
// "sha256:" prefix and any case; anything that is not 64 hex characters
// returns "", so a caller falls back to Kernel rather than inventing a key.
func KernelForDigest(fcVersion, digest string) string {
	d := strings.ToLower(strings.TrimSpace(digest))
	d = strings.TrimPrefix(d, "sha256:")
	if fcVersion == "" || len(d) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(d); err != nil {
		return ""
	}
	return Kernel(fcVersion) + "-" + d
}

// IsParentBase reports whether storageKey names the parent ext4 for an
// arch the box supports. It is the gRPC allow-list for vmmd's
// MountParentExt4ReadOnly: anything else (an app base, a layer, an
// arbitrary blob) is refused at the wire, so a misbehaving caller cannot
// read arbitrary storage through vmmd's loopback mount. The host arch's
// sibling is accepted too, for a mixed amd64/arm64 cluster.
func IsParentBase(storageKey string) bool {
	if storageKey == "" {
		return false
	}
	for _, alt := range ParentBaseAliases() {
		if storageKey == alt {
			return true
		}
	}
	return false
}

// ParentBaseAliases is every key IsParentBase accepts: the parent base for
// this host's arch and its sibling arch.
func ParentBaseAliases() []string {
	arches := []string{goruntime.GOARCH}
	switch goruntime.GOARCH {
	case ArchAMD64:
		arches = append(arches, ArchARM64)
	case ArchARM64:
		arches = append(arches, ArchAMD64)
	}
	out := make([]string, 0, len(arches))
	for _, a := range arches {
		out = append(out, BaseForArch(ParentBaseRuntime, a))
	}
	return out
}

// Warm sandbox session snapshots (ADR-20261027090013 §12). A preset's
// snapshot holds only platform drives, so every account's sessions share
// it; a template's holds the account's own image, so its namespace names
// the account and no other account's session restores it.
const sandboxPresetSnapshotNamespace = "sandbox-preset"

// SandboxSnapshotNamespace is the capture namespace of a session's warm
// snapshot: accountID's own for an image session, the shared preset one
// otherwise.
func SandboxSnapshotNamespace(accountID string, image bool) string {
	if image {
		return "sandbox-template-" + accountID
	}
	return sandboxPresetSnapshotNamespace
}

// IsSandboxSnapshotKey reports whether key is a capture memory key a session
// of accountID may restore (snap/<namespace>/captures/<id>/v2/mem).
func IsSandboxSnapshotKey(key, accountID string, image bool) bool {
	rest, ok := strings.CutPrefix(key, "snap/"+SandboxSnapshotNamespace(accountID, image)+"/captures/")
	id, ok2 := strings.CutSuffix(rest, "/v2/mem")
	return ok && ok2 && id != "" && !strings.ContainsAny(id, "/.")
}

// SandboxSessionSnapshotNamespace is the capture namespace of accountID's
// paused persistent sessions (ADR-20261122132055 §2). A pause capture holds
// what the session's guest held, so only that account's sessions restore it,
// and the namespace never names another kind of capture.
func SandboxSessionSnapshotNamespace(accountID string) string {
	return "sandbox-session-" + accountID
}

// IsSandboxSessionSnapshotKey reports whether key is a pause capture's
// memory key a session of accountID may restore
// (snap/sandbox-session-<account>/captures/<id>/v2/mem).
func IsSandboxSessionSnapshotKey(key, accountID string) bool {
	if accountID == "" || strings.ContainsAny(accountID, "/.") {
		return false
	}
	rest, ok := strings.CutPrefix(key, "snap/"+SandboxSessionSnapshotNamespace(accountID)+"/captures/")
	id, ok2 := strings.CutSuffix(rest, "/v2/mem")
	return ok && ok2 && id != "" && !strings.ContainsAny(id, "/.")
}

// SandboxImageIdentity is what a session image's warm snapshot is kept
// under: a template's build app (every build of one template shares its
// snapshot slot, so a rebuild replaces it), or the image key itself.
func SandboxImageIdentity(imageKey string) string {
	if IsSandboxTemplateLayer(imageKey) {
		dir, _, _ := strings.Cut(strings.TrimPrefix(imageKey, "apps/"), "/")
		return "apps/" + dir
	}
	return imageKey
}

// SandboxScreenshot is the artifact key of a gregale_browser action's
// screenshot (ADR-20261117065818 §5). vmmd derives it from the session it
// runs and the action's ID, so no key travels on the wire; every part is a
// UUID.
func SandboxScreenshot(accountID, sandboxID, actionID string) string {
	return "sandbox-screenshots/" + accountID + "/" + sandboxID + "/" + actionID + ".jpg"
}

// SandboxRunFile is where file n, from 1, of a desktop run's output folder
// lives (ADR-20261215080439 amendment 8); actionID is the action that stored
// it. The guest's own name for the file is only in the run's row.
func SandboxRunFile(accountID, sandboxID, actionID string, n int) string {
	return "sandbox-run-files/" + accountID + "/" + sandboxID + "/" + actionID + "/" + strconv.Itoa(n)
}

// SandboxPDF is where a pdf action's kept PDF lives (ADR-20261208072512 §3).
func SandboxPDF(accountID, sandboxID, actionID string) string {
	return "sandbox-pdfs/" + accountID + "/" + sandboxID + "/" + actionID + ".pdf"
}

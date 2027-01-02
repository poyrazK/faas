// Package storagegrant decides which shared-store objects a compute node may
// reach and signs per-object URLs for them (ADR-20261117190000).
//
// Resolve is the only parser of the artifact keyspace for this purpose: it
// maps a key to the subject that owns it, and secretd admits a grant only
// when that subject is placed on the calling node. A key it does not know is
// refused, so a new key class must be added here before it ships.
package storagegrant

// adr: 20261117190000

import (
	"strconv"
	"strings"
)

// Class is the kind of subject that owns a key.
type Class string

const (
	// ClassPlatform keys (base images, kernels, agent and sandbox layers,
	// the shared sandbox preset snapshot, base scan sidecars) are readable
	// by every node; a node may create one or replace the one it read,
	// conditioned on its ETag or generation (ADR amendment 1: compute
	// imaged stages and patches bases, and their integrity rests on the
	// control plane's signature, not on who wrote them).
	ClassPlatform Class = "platform"
	// ClassDeployment keys belong to one deployment of one app.
	ClassDeployment Class = "deployment"
	// ClassSandboxAccount keys belong to one account's sandbox sessions.
	ClassSandboxAccount Class = "sandbox_account"
	// ClassSandboxVolume keys are one account's sandbox volumes: chunks named
	// by their content, and backup manifests. A node that holds one of the
	// account's volumes reads and creates them, and replaces none.
	ClassSandboxVolume Class = "sandbox_volume"
	// ClassSandboxVolumeInput keys are what a node writing such a volume only
	// reads: uploaded files, and the fences of a chunk collection.
	ClassSandboxVolumeInput Class = "sandbox_volume_input"
	// ClassSandboxArchive keys are written once under an ID of their own by a
	// node running one of the account's sandbox sessions: kept workspaces and
	// the files an agent saves.
	ClassSandboxArchive Class = "sandbox_archive"
	// ClassBrowserProfile keys are the saves of one browser or desktop
	// profile (Subject.Object). Its owner may be an organization, so the
	// node must run a session that holds the profile, not one of the owner's.
	ClassBrowserProfile Class = "browser_profile"
	// ClassAgentRunInput keys are the input drives of an account's hosted
	// agent runs. agentd writes them; the node running the run reads them.
	ClassAgentRunInput Class = "agent_run_input"
	// ClassAgentContextImage keys are an account's agent context images: a
	// node building one of its versions writes them, and nodes running its
	// agent runs read them.
	ClassAgentContextImage Class = "agent_context_image"
	// ClassAgentContextArchive keys are the source archives such a build
	// reads.
	ClassAgentContextArchive Class = "agent_context_archive"
	// ClassAgentSetupImage keys are an account's saved agent setups: a node
	// building one writes them, and nodes running its agent runs read them.
	ClassAgentSetupImage Class = "agent_setup_image"
	// ClassJob keys belong to one job.
	ClassJob Class = "job"
	// ClassBuild keys (a build's uploaded source) belong to one build.
	ClassBuild Class = "build"
	// ClassBuildOutput keys (a build's SBOM) are created by the node
	// running that build.
	ClassBuildOutput Class = "build_output"
	// ClassSharedImage keys are prepared copies of public images
	// (ADR-20261225133000): every node may read one, and only the node
	// building it may create it.
	ClassSharedImage Class = "shared_image"
	// ClassUnknown keys are refused.
	ClassUnknown Class = "unknown"
)

// Subject is what owns a key. ID is a deployment, account, job or shared
// image ID;
// it is empty for platform keys.
type Subject struct {
	Class Class
	ID    string
	// Object narrows an account's key to one thing the node must hold: the
	// profile of a ClassBrowserProfile key.
	Object string
}

// sealedSuffix is the twin a sealed snapshot object is stored under.
const sealedSuffix = ".age"

// Resolve maps key to its owning subject. It never touches the store or
// the database, and it refuses anything not in the ADR's table: path
// traversal, empty segments, non-canonical IDs and unknown prefixes.
func Resolve(key string) Subject {
	unknown := Subject{Class: ClassUnknown}
	if key == "" || len(key) > 1024 || strings.HasPrefix(key, "/") || strings.Contains(key, "//") ||
		strings.Contains(key, "..") || strings.ContainsAny(key, "\\\x00?#") {
		return unknown
	}
	top, rest, ok := strings.Cut(key, "/")
	if !ok || rest == "" {
		return unknown
	}
	switch top {
	case "base", "kernel":
		return Subject{Class: ClassPlatform}
	case "sigs":
		// sigs/<key>.sig is the signature of <key> and belongs to its
		// owner (pkg/cosign SignatureKey).
		if inner, ok := strings.CutSuffix(rest, ".sig"); ok && !strings.HasPrefix(inner, "sigs/") {
			return Resolve(inner)
		}
	case "scans":
		// Grype sidecars of platform bases (pkg/wire BaseScanKeyForArch,
		// ScanKeyForBaseKey): scans/<base name>.scan.json, or
		// scans/generations/<sha256>/<base name>.scan.json for a
		// generation-addressed base (storagekey.BaseGeneration).
		if name, ok := strings.CutSuffix(rest, ".scan.json"); ok && baseScanName(name) {
			return Subject{Class: ClassPlatform}
		}
	case "sboms":
		if build, ok := strings.CutSuffix(rest, ".cdx.json"); ok && canonicalUUID(build) {
			return Subject{Class: ClassBuildOutput, ID: build}
		}
	case "snap":
		return resolveSnapshot(rest)
	case "apps":
		return resolveAppLayer(rest)
	case "layers":
		if dep, ok := strings.CutSuffix(rest, ".ext4"); ok && canonicalUUID(dep) {
			return Subject{Class: ClassDeployment, ID: dep}
		}
	case "jobs":
		name, ok := strings.CutSuffix(rest, ".ext4")
		if !ok {
			return unknown
		}
		if id, ok := strings.CutPrefix(name, "shared-"); ok && canonicalUUID(id) {
			return Subject{Class: ClassSharedImage, ID: id}
		}
		job, artifact, attempt := strings.Cut(name, "__")
		if canonicalUUID(job) && (!attempt || canonicalUUID(artifact)) {
			return Subject{Class: ClassJob, ID: job}
		}
	case "sources":
		if build, ok := strings.CutSuffix(rest, ".tar.gz"); ok && canonicalUUID(build) {
			return Subject{Class: ClassBuild, ID: build}
		}
	case "agents":
		return resolveAgents(rest)
	case "agent-contexts":
		return resolveAgentContext(rest)
	case "agent-setups":
		// <account>/<sha256>.ext4 (agentrunproto.SetupImageKey).
		if account, name, ok := strings.Cut(rest, "/"); ok && canonicalUUID(account) {
			if sum, ok := strings.CutSuffix(name, ".ext4"); ok && sha256Hex(sum) {
				return Subject{Class: ClassAgentSetupImage, ID: account}
			}
		}
	case "agent-artifacts":
		// <account>/<artifact> (pkg/agentartifacts Key).
		if account, id, ok := strings.Cut(rest, "/"); ok && canonicalUUID(account) && canonicalUUID(id) {
			return Subject{Class: ClassSandboxArchive, ID: account}
		}
	case "sandbox-volumes":
		return resolveSandboxVolume(rest)
	case "sandbox-volume-uploads":
		// <account>/<upload> (ADR-20261228053000 §3).
		if account, upload, ok := strings.Cut(rest, "/"); ok && canonicalUUID(account) && canonicalUUID(upload) {
			return Subject{Class: ClassSandboxVolumeInput, ID: account}
		}
	case "sandbox-run-files":
		// <account>/<session>/<action>/<n>: a desktop run's kept files
		// (ADR-20261215080439 amendment 8).
		parts := strings.Split(rest, "/")
		if len(parts) == 4 && canonicalUUID(parts[0]) && canonicalUUID(parts[1]) && canonicalUUID(parts[2]) {
			if n, err := strconv.Atoi(parts[3]); err == nil && n > 0 && strconv.Itoa(n) == parts[3] {
				return Subject{Class: ClassSandboxAccount, ID: parts[0]}
			}
		}
	case "sandbox-screenshots", "sandbox-pdfs":
		// <account>/<session>/<action>.jpg, or .pdf for a pdf action's kept
		// copy (ADR-20261208072512 §3).
		ext := ".jpg"
		if top == "sandbox-pdfs" {
			ext = ".pdf"
		}
		parts := strings.Split(rest, "/")
		if len(parts) == 3 && canonicalUUID(parts[0]) && canonicalUUID(parts[1]) {
			if action, ok := strings.CutSuffix(parts[2], ext); ok && canonicalUUID(action) {
				return Subject{Class: ClassSandboxAccount, ID: parts[0]}
			}
		}
	}
	return unknown
}

// resolveSandboxVolume handles <account>/chunks/<sha256>,
// <account>/<volume>/backups/<backup>.json and <account>/gc/fence-<minute>
// (pkg/volbackup). A collection's own state is the control plane's.
func resolveSandboxVolume(rest string) Subject {
	unknown := Subject{Class: ClassUnknown}
	parts := strings.Split(rest, "/")
	if !canonicalUUID(parts[0]) {
		return unknown
	}
	switch {
	case len(parts) == 3 && parts[1] == "chunks" && sha256Hex(parts[2]):
		return Subject{Class: ClassSandboxVolume, ID: parts[0]}
	case len(parts) == 3 && parts[1] == "gc":
		slot, ok := strings.CutPrefix(parts[2], "fence-")
		if n, err := strconv.ParseInt(slot, 10, 64); ok && err == nil && n >= 0 && strconv.FormatInt(n, 10) == slot {
			return Subject{Class: ClassSandboxVolumeInput, ID: parts[0]}
		}
	case len(parts) == 4 && canonicalUUID(parts[1]) && parts[2] == "backups":
		if backup, ok := strings.CutSuffix(parts[3], ".json"); ok && canonicalUUID(backup) {
			return Subject{Class: ClassSandboxVolume, ID: parts[0]}
		}
	}
	return unknown
}

// resolveAgents handles the agents/ keys a node reads or writes. The others
// (checkpoints, outputs, conversation files, checkout references) are the
// control plane's.
func resolveAgents(rest string) Subject {
	unknown := Subject{Class: ClassUnknown}
	parts := strings.Split(rest, "/")
	switch {
	case parts[0] == "inputs":
		return resolveAgentRunInput(parts[1:])
	case len(parts) < 3 || !canonicalUUID(parts[1]) || (parts[0] != "workspaces" && !canonicalUUID(parts[2])):
		return unknown
	}
	last := parts[len(parts)-1]
	if parts[0] != "workspaces" {
		// Profile saves and recording segments are sealed (pkg/crashcrypt).
		last = strings.TrimSuffix(last, sealedSuffix)
	}
	switch parts[0] {
	case "workspaces":
		// <account>/<snapshot>/<reservation>.tar.gz, or <account>/<snapshot>.tar.gz
		// for a direct upload (agents.ValidSandboxSnapshotKey).
		id, ok := strings.CutSuffix(last, ".tar.gz")
		if ok && canonicalUUID(id) && (len(parts) == 3 || len(parts) == 4 && canonicalUUID(parts[2])) {
			return Subject{Class: ClassSandboxArchive, ID: parts[1]}
		}
	case "browser-profiles":
		// <account>/<profile>/<save>.tar.gz
		if len(parts) == 4 {
			if save, ok := strings.CutSuffix(last, ".tar.gz"); ok && canonicalUUID(save) {
				return Subject{Class: ClassBrowserProfile, ID: parts[1], Object: parts[2]}
			}
		}
	case "browser-recordings":
		// <account>/<session>/<segment>.seg. A segment's retry reuses its
		// key, so these may be replaced.
		if len(parts) == 4 {
			if n, ok := strings.CutSuffix(last, ".seg"); ok && len(n) == 6 && strings.Trim(n, "0123456789") == "" {
				return Subject{Class: ClassSandboxAccount, ID: parts[1]}
			}
		}
	}
	return unknown
}

// resolveAgentRunInput handles images/<account>/<sha256>.img,
// workspaces/<account>/<run>.img and rewinds/<account>/<run>/<step>.img
// under agents/inputs/ (pkg/agentrunproto).
func resolveAgentRunInput(parts []string) Subject {
	unknown := Subject{Class: ClassUnknown}
	if len(parts) < 3 || !canonicalUUID(parts[1]) {
		return unknown
	}
	name, ok := strings.CutSuffix(parts[len(parts)-1], ".img")
	if !ok {
		return unknown
	}
	switch {
	case len(parts) == 3 && parts[0] == "images" && sha256Hex(name),
		len(parts) == 3 && parts[0] == "workspaces" && canonicalUUID(name):
	case len(parts) == 4 && parts[0] == "rewinds" && canonicalUUID(parts[2]):
		if step, err := strconv.Atoi(name); err != nil || step < 0 || strconv.Itoa(step) != name {
			return unknown
		}
	default:
		return unknown
	}
	return Subject{Class: ClassAgentRunInput, ID: parts[1]}
}

// resolveAgentContext handles <account>/archives/<sha256>.tar.gz and
// <account>/images/<kind>/<sha256>.ext4 (pkg/agentcontext).
func resolveAgentContext(rest string) Subject {
	parts := strings.Split(rest, "/")
	if canonicalUUID(parts[0]) {
		switch {
		case len(parts) == 3 && parts[1] == "archives":
			if sum, ok := strings.CutSuffix(parts[2], ".tar.gz"); ok && sha256Hex(sum) {
				return Subject{Class: ClassAgentContextArchive, ID: parts[0]}
			}
		case len(parts) == 4 && parts[1] == "images" && plainSegment(parts[2]):
			if sum, ok := strings.CutSuffix(parts[3], ".ext4"); ok && sha256Hex(sum) {
				return Subject{Class: ClassAgentContextImage, ID: parts[0]}
			}
		}
	}
	return Subject{Class: ClassUnknown}
}

func sha256Hex(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }

// resolveSnapshot handles snap/<namespace>/<object...>.
func resolveSnapshot(rest string) Subject {
	unknown := Subject{Class: ClassUnknown}
	namespace, object, ok := strings.Cut(rest, "/")
	if !ok || !snapshotObject(object) {
		return unknown
	}
	switch {
	case canonicalUUID(namespace):
		return Subject{Class: ClassDeployment, ID: namespace}
	case namespace == "sandbox-preset":
		return Subject{Class: ClassPlatform}
	}
	for _, own := range []string{"sandbox-template-", "sandbox-session-"} {
		if account, ok := strings.CutPrefix(namespace, own); ok && canonicalUUID(account) {
			return Subject{Class: ClassSandboxAccount, ID: account}
		}
	}
	return unknown
}

// snapshotObject reports whether object is one of a snapshot namespace's
// object shapes: <name>, warm/<name>, captures/<id>/v2/<name> or
// warm/captures/<id>/v2/<name>, each optionally with the sealed twin suffix.
func snapshotObject(object string) bool {
	object = strings.TrimSuffix(object, sealedSuffix)
	object = strings.TrimPrefix(object, "warm/")
	parts := strings.Split(object, "/")
	switch len(parts) {
	case 1:
		return plainSegment(parts[0])
	case 4:
		return parts[0] == "captures" && plainSegment(parts[1]) && parts[2] == "v2" && plainSegment(parts[3])
	}
	return false
}

// resolveAppLayer handles apps/<slug>/<deployment>[-<sidecar>].ext4.
func resolveAppLayer(rest string) Subject {
	unknown := Subject{Class: ClassUnknown}
	slug, file, ok := strings.Cut(rest, "/")
	if !ok || !plainSegment(slug) || strings.Contains(file, "/") {
		return unknown
	}
	name, ok := strings.CutSuffix(file, ".ext4")
	if !ok || len(name) < 36 {
		return unknown
	}
	dep, sidecar := name[:36], name[36:]
	if !canonicalUUID(dep) {
		return unknown
	}
	if sidecar != "" {
		if s, ok := strings.CutPrefix(sidecar, "-"); !ok || !plainSegment(s) {
			return unknown
		}
	}
	return Subject{Class: ClassDeployment, ID: dep}
}

// plainSegment is a non-empty path segment of safe characters.
func plainSegment(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, c := range s {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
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

// baseScanName reports whether name, from scans/<name>.scan.json, names a
// platform base: a bare base file name, or generations/<sha256 hex>/<bare
// base file name>.
func baseScanName(name string) bool {
	if gen, ok := strings.CutPrefix(name, "generations/"); ok {
		sum, base, ok := strings.Cut(gen, "/")
		if !ok || !sha256Hex(sum) {
			return false
		}
		name = base
	}
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

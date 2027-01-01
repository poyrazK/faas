package api

// Named sandbox volumes (ADR-20261209094558 §2): an account's volumes apart
// from any session. One session attaches a volume read-write at a time; any
// number attach a stored version of it read-only. Volumes attach at create.

import (
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
)

// Named volume attachment modes.
const (
	SandboxVolumeModeRW = "rw"
	SandboxVolumeModeRO = "ro"
)

// Named volume problem codes.
const (
	// CodeSandboxVolumeExists: the account has a volume of that name.
	CodeSandboxVolumeExists = "sandbox_volume_exists"
	// CodeSandboxVolumeNotFound: no such volume, or a deleted one.
	CodeSandboxVolumeNotFound = "sandbox_volume_not_found"
	// CodeSandboxVolumeVersionNotFound: the volume has no stored version of
	// that ID.
	CodeSandboxVolumeVersionNotFound = "sandbox_volume_version_not_found"
	// CodeSandboxVolumeInUse: a session writes the volume, or a live
	// session attaches it.
	CodeSandboxVolumeInUse = "sandbox_volume_in_use"
	// CodeSandboxVolumeRWAttached: a fork or checkpoint of a session holding
	// a named volume read-write, or reading one that had no version.
	CodeSandboxVolumeRWAttached = "sandbox_volume_rw_attached"
	// CodeSandboxVolumeCopying: the volume's copy of another volume's
	// version (from_version) is not stored yet; retry shortly.
	CodeSandboxVolumeCopying = "sandbox_volume_copying"
	// CodeSandboxVolumeUploading: files uploaded to the volume are not in a
	// version yet; retryable.
	CodeSandboxVolumeUploading = "sandbox_volume_uploading"
	// CodeSandboxVolumeFileNotFound: the version has no file or directory at
	// the path, or the volume no such upload.
	CodeSandboxVolumeFileNotFound = "sandbox_volume_file_not_found"
	// CodeSandboxVolumeFileUnreadable: the path is not what was asked for (a
	// directory, a symlink), or the filesystem there cannot be read.
	CodeSandboxVolumeFileUnreadable = "sandbox_volume_file_unreadable"
	// CodeSandboxVolumeFileTooLarge: the file is over what is served without
	// a session.
	CodeSandboxVolumeFileTooLarge = "sandbox_volume_file_too_large"
	// CodeSandboxVolumeVersionBehind: a paused session writes a named volume
	// whose newest copy only its pause's node holds, and that node has not
	// taken the resume back within SandboxPinnedResumeWaitSec. It resumes
	// only once the owner accepts booting from the newest stored version
	// (ADR-20261209094558 amendment 1). Also an upload to a volume whose last
	// writer ended without storing its last writes.
	CodeSandboxVolumeVersionBehind = "sandbox_volume_version_behind"
)

// Pause modes (ADR-20261224185300): full keeps the session's memory and
// disk, so its processes run on after the resume; filesystem keeps the disk
// alone, so the pause is quick whatever the memory size and the resume starts
// the session fresh on the same files.
const (
	SandboxPauseFull       = "full"
	SandboxPauseFilesystem = "filesystem"
)

// PauseSandboxRequest is POST /v1/sandboxes/{id}/pause's optional body.
type PauseSandboxRequest struct {
	// Mode is SandboxPauseFull (the default) or SandboxPauseFilesystem.
	Mode string `json:"mode,omitempty"`
}

// ResumeSandboxRequest is POST /v1/sandboxes/{id}/resume's optional body.
type ResumeSandboxRequest struct {
	// AcceptOlderVolumeVersions accepts that a session refused with
	// sandbox_volume_version_behind boots from its written volumes' newest
	// stored versions, without its memory, losing what it wrote since
	// them.
	AcceptOlderVolumeVersions bool `json:"accept_older_volume_versions,omitempty"`
}

// SandboxVolumeAttach is one named volume a new session attaches.
type SandboxVolumeAttach struct {
	// Volume is the volume's ID or name.
	Volume string `json:"volume"`
	// MountPath is where the guest mounts it: absolute, outside the system
	// directories, /workspace and /tmp, and not inside another attachment.
	MountPath string `json:"mount_path"`
	// Mode is rw (the default; the session takes the writer lease) or ro.
	Mode string `json:"mode,omitempty"`
	// Version pins a read-only attachment; empty is the newest stored
	// version at create.
	Version string `json:"version,omitempty"`
}

// SandboxVolumeAttachment is a named volume a session attached.
type SandboxVolumeAttachment struct {
	VolumeID  string `json:"volume_id"`
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	Mode      string `json:"mode"`
	Version   string `json:"version,omitempty"`
}

// CreateSandboxVolumeRequest is POST /v1/sandbox-volumes.
type CreateSandboxVolumeRequest struct {
	Name string `json:"name"`
	// SizeGB is required for an empty volume. With FromVersion, 0 takes
	// the source volume's size, and a smaller one is refused.
	SizeGB int               `json:"size_gb,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	// FromVersion creates the volume from a stored version of another of
	// the account's volumes: a manifest copy that shares its chunks. The
	// volume attaches once the copy is stored (copy_from_version clears).
	FromVersion string `json:"from_version,omitempty"`
}

// GrowSandboxVolumeRequest is PATCH /v1/sandbox-volumes/{id}.
type GrowSandboxVolumeRequest struct {
	SizeGB int `json:"size_gb"`
}

// SandboxVolume is one named volume.
type SandboxVolume struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	SizeGB int    `json:"size_gb"`
	// WriterSandboxID is the session attaching it read-write, if any.
	WriterSandboxID string `json:"writer_sandbox_id,omitempty"`
	// WriterJobRunID is the job run writing it, if any.
	WriterJobRunID string `json:"writer_job_run_id,omitempty"`
	// VersionRequestedAt is when a version was asked of the writer
	// (POST /v1/sandbox-volumes/{id}/versions) and not yet stored; the
	// version that answers it is the first newer than it.
	VersionRequestedAt *time.Time `json:"version_requested_at,omitempty"`
	// CopyFromVersion is the version the volume was created from, or is
	// being rolled back to, while that is not stored yet; no session
	// attaches it until then.
	CopyFromVersion string `json:"copy_from_version,omitempty"`
	// PendingUploads counts the uploads and other changes to its files not yet
	// in a version; no
	// session attaches it read-write until they are.
	PendingUploads int                   `json:"pending_uploads,omitempty"`
	LatestVersion  *SandboxVolumeVersion `json:"latest_version,omitempty"`
	// StoredBytes is what its stored versions keep, billed as sandbox
	// storage.
	StoredBytes int64             `json:"stored_bytes"`
	Labels      map[string]string `json:"labels,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
}

// SandboxVolumeVersion is one stored backup of a named volume.
type SandboxVolumeVersion struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	SandboxID string `json:"sandbox_id,omitempty"`
	// JobRunID is the job run that wrote it, if one did.
	JobRunID  string     `json:"job_run_id,omitempty"`
	SizeBytes int64      `json:"size_bytes"`
	CreatedAt time.Time  `json:"created_at"`
	StoredAt  *time.Time `json:"stored_at,omitempty"`
}

// RollbackSandboxVolumeRequest is POST /v1/sandbox-volumes/{id}/rollback.
type RollbackSandboxVolumeRequest struct {
	// Version is one of the volume's stored versions.
	Version string `json:"version"`
}

// SandboxVolumeFile is a file or directory of a volume's stored version.
type SandboxVolumeFile struct {
	Name string `json:"name"`
	// Type is file, dir, symlink or other.
	Type string `json:"type"`
	// Mode is the permission bits in octal, such as 0644.
	Mode       string    `json:"mode"`
	SizeBytes  int64     `json:"size_bytes"`
	ModifiedAt time.Time `json:"modified_at"`
	// Target is where a symlink points.
	Target string `json:"target,omitempty"`
}

// SandboxVolumeFileList is GET /v1/sandbox-volumes/{id}/files:list: a
// directory's entries by name.
type SandboxVolumeFileList struct {
	// Version is the stored version listed; empty when the volume has none.
	Version string              `json:"version,omitempty"`
	Path    string              `json:"path"`
	Items   []SandboxVolumeFile `json:"items"`
	// NextCursor asks for the entries after these.
	NextCursor string `json:"next_cursor,omitempty"`
}

// How two versions of a volume differ at a path.
const (
	SandboxVolumeChangeAdded    = "added"
	SandboxVolumeChangeRemoved  = "removed"
	SandboxVolumeChangeModified = "modified"
)

// SandboxVolumeChange is one path that two versions hold differently. A
// directory that was added or removed stands for all that is in it.
type SandboxVolumeChange struct {
	Path string `json:"path"`
	// Change is added, removed or modified: other contents, or another type,
	// mode or owner.
	Change string `json:"change"`
	// From is what the from version has there, To what the to version has.
	From *SandboxVolumeFile `json:"from,omitempty"`
	To   *SandboxVolumeFile `json:"to,omitempty"`
}

// SandboxVolumeDiff is GET /v1/sandbox-volumes/{id}/files:diff: what changed
// from one stored version to another, by path.
type SandboxVolumeDiff struct {
	From  string                `json:"from"`
	To    string                `json:"to"`
	Path  string                `json:"path"`
	Items []SandboxVolumeChange `json:"items"`
	// Truncated: there may be more changes; compare a directory with path.
	Truncated bool `json:"truncated,omitempty"`
}

// What a change to a volume's files does.
const (
	SandboxVolumeUploadFile    = "upload"
	SandboxVolumeDeleteFile    = "delete"
	SandboxVolumeMoveFile      = "move"
	SandboxVolumeMakeDirectory = "mkdir"
)

// SandboxVolumeOperations are all of them.
var SandboxVolumeOperations = []string{SandboxVolumeUploadFile, SandboxVolumeDeleteFile, SandboxVolumeMoveFile, SandboxVolumeMakeDirectory}

// MoveSandboxVolumeFileRequest is POST /v1/sandbox-volumes/{id}/files:move.
type MoveSandboxVolumeFileRequest struct {
	From string `json:"from"`
	// To is the new path; nothing may be there.
	To string `json:"to"`
}

// MakeSandboxVolumeDirectoryRequest is
// POST /v1/sandbox-volumes/{id}/files:mkdir.
type MakeSandboxVolumeDirectoryRequest struct {
	Path string `json:"path"`
}

// Upload states.
const (
	SandboxVolumeUploadPending = "pending"
	SandboxVolumeUploadApplied = "applied"
	SandboxVolumeUploadFailed  = "failed"
)

// SandboxVolumeUpload is a file on its way into a volume, or another change
// to its files.
type SandboxVolumeUpload struct {
	ID       string `json:"id"`
	VolumeID string `json:"volume_id"`
	// Operation is one of SandboxVolumeOperations.
	Operation string `json:"operation"`
	Path      string `json:"path"`
	// ToPath is where a move takes Path.
	ToPath string `json:"to_path,omitempty"`
	// Recursive: a delete that takes a directory with what is in it.
	Recursive bool `json:"recursive,omitempty"`
	// SizeBytes and SHA256 describe an upload's bytes.
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
	// State is SandboxVolumeUploadPending, Applied or Failed.
	State string `json:"state"`
	// Version has the change, once applied.
	Version string `json:"version,omitempty"`
	// Error says why it failed.
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// SandboxVolumeVersionHeader names the version a download came from.
const SandboxVolumeVersionHeader = "X-Gregale-Volume-Version"

// SandboxVolumeUploadPathProblem says why an upload's path, from the
// volume's root, is refused, or "". A node writes it with a tool whose
// script takes no other characters.
func SandboxVolumeUploadPathProblem(p string) string {
	switch {
	case !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/":
		return "path must name a file from the volume's root, such as /models/weights.bin"
	case len(p) > 1024 || strings.Count(p, "/") > 32:
		return "path is longer than 1024 bytes or deeper than 32 directories"
	}
	for name := range strings.SplitSeq(p[1:], "/") {
		if len(name) > 255 {
			return "a file or directory name is longer than 255 bytes"
		}
	}
	for _, r := range p {
		if ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._@+-", r); !ok {
			return "a path written without a session holds letters, digits, . _ @ + - and / only; use a session for other names"
		}
	}
	return ""
}

// SandboxVolumeList is GET /v1/sandbox-volumes, newest first.
type SandboxVolumeList struct {
	Items []SandboxVolume `json:"items"`
}

// SandboxVolumeVersionList is GET /v1/sandbox-volumes/{id}/versions, newest
// first.
type SandboxVolumeVersionList struct {
	Items []SandboxVolumeVersion `json:"items"`
}

// ValidSandboxVolumeName reports a volume name: 1-63 lowercase letters,
// digits and inner hyphens, as a template's.
func ValidSandboxVolumeName(name string) bool { return ValidSandboxTemplateName(name) }

// sandboxVolumeReservedPaths are the guest directories a named volume never
// mounts on or under. /var holds system state the guest and Docker need
// (/var/lib/docker, /var/log).
var sandboxVolumeReservedPaths = []string{"/proc", "/sys", "/dev", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32",
	"/lib64", "/libx32", "/workspace", "/tmp", "/run", "/boot", "/var"}

// SandboxVolumeMountPathProblem says why a mount path is refused, or "".
func SandboxVolumeMountPathProblem(p string) string {
	switch {
	case p == "" || !strings.HasPrefix(p, "/"):
		return "mount_path must be absolute"
	case len(p) > SandboxVolumeMountPathMax:
		return fmt.Sprintf("mount_path is longer than %d bytes", SandboxVolumeMountPathMax)
	case path.Clean(p) != p:
		return "mount_path must be clean (no trailing slash, '.', '..' or '//')"
	case p == "/":
		return "mount_path cannot be /"
	case strings.ContainsAny(p, " \t\n\\,:\"\x00"):
		return "mount_path cannot hold spaces, commas, colons, quotes or backslashes"
	}
	for _, r := range sandboxVolumeReservedPaths {
		if p == r || strings.HasPrefix(p, r+"/") {
			return fmt.Sprintf("mount_path cannot be %s or inside it", r)
		}
	}
	return ""
}

// SandboxVolumeMountsNest reports whether one mount path is inside the
// other, or they are the same.
func SandboxVolumeMountsNest(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// ErrSandboxVolumeExists is a volume naming one the account has.
func ErrSandboxVolumeExists(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeExists, "Sandbox volume exists",
		fmt.Sprintf("the account already has a sandbox volume named %q; delete it or pick another name", name))
}

// ErrSandboxVolumeNotFound is a reference to no live volume.
func ErrSandboxVolumeNotFound(ref string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxVolumeNotFound, "Sandbox volume not found",
		fmt.Sprintf("the account has no sandbox volume %q", ref))
}

// ErrSandboxVolumeVersionNotFound is a read-only attachment naming a version
// the volume has not stored.
func ErrSandboxVolumeVersionNotFound(volume string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxVolumeVersionNotFound, "Sandbox volume version not found",
		fmt.Sprintf("sandbox volume %q has no stored version of that ID; list them with GET /v1/sandbox-volumes/{id}/versions", volume))
}

// ErrSandboxVolumeInUse is a second writer, or a grow or delete of a volume
// a session uses.
func ErrSandboxVolumeInUse(volume, writer string) *Problem {
	detail := fmt.Sprintf("sandbox volume %q is attached by a live session", volume)
	if writer != "" {
		detail = fmt.Sprintf("sandbox volume %q is written by sandbox %s; a volume has one writer at a time. Attach a version read-only, or wait for that session to end", volume, writer)
	}
	return NewProblem(http.StatusConflict, CodeSandboxVolumeInUse, "Sandbox volume in use", detail)
}

// ErrSandboxVolumeWrittenByJob is a volume a job run is writing.
func ErrSandboxVolumeWrittenByJob(volume, runID string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeInUse, "Sandbox volume in use",
		fmt.Sprintf("sandbox volume %q is written by job run %s; a volume has one writer at a time. Attach a version read-only, or wait for that run to end", volume, runID))
}

// ErrSandboxVolumeUsedByJobs is a delete of a volume that jobs attach.
func ErrSandboxVolumeUsedByJobs(volume string, jobs int) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeInUse, "Sandbox volume in use",
		fmt.Sprintf("sandbox volume %q is attached by %d job(s); remove it from them, or delete them, and let their runs end", volume, jobs))
}

// ErrSandboxVolumeReadByApps is a delete of a volume that apps attach, or
// that a deployment they can still roll back to reads.
func ErrSandboxVolumeReadByApps(volume string, apps int) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeInUse, "Sandbox volume in use",
		fmt.Sprintf("sandbox volume %q is read by %d app(s); remove it from them and deploy, or delete them. An app's last %d replaced deployments also keep the volumes they read, and so does a deleted app until it can no longer be restored",
			volume, apps, AppVolumeRollbackDeploymentsKept))
}

// ErrSandboxVolumeCheckpointed is a delete of a volume that live
// checkpoints' sessions attach.
func ErrSandboxVolumeCheckpointed(volume string, checkpoints int) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeInUse, "Sandbox volume in use",
		fmt.Sprintf("sandbox volume %q is attached by %d live sandbox checkpoint(s); delete them first", volume, checkpoints))
}

// ErrSandboxVolumeCopying is an attach of a volume whose from_version copy
// is not stored yet.
func ErrSandboxVolumeCopying() *Problem {
	p := NewProblem(http.StatusConflict, CodeSandboxVolumeCopying, "Sandbox volume copy in progress",
		"the volume's copy or rollback is not stored yet; retry in a few seconds")
	retry := true
	p.Retryable = &retry
	return p
}

// ErrSandboxVolumeUploading is a writer, a rollback or another change of a
// volume whose uploaded files are not in a version yet.
func ErrSandboxVolumeUploading() *Problem {
	p := NewProblem(http.StatusConflict, CodeSandboxVolumeUploading, "Sandbox volume upload in progress",
		"files uploaded, moved or deleted without a session are not stored in a version yet; retry in a few seconds")
	retry := true
	p.Retryable = &retry
	return p
}

// ErrSandboxVolumeUnsaved is an upload to a volume whose last writer ended
// before its last writes were stored: the version the file would go into
// does not have them, and would replace the copy that does.
func ErrSandboxVolumeUnsaved() *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeVersionBehind, "Sandbox volume has unsaved writes",
		"the session that wrote the volume last ended before all its writes were stored, and a change made now would replace them. "+
			"Start a session that attaches the volume read-write and close it, then try again; or roll the volume back to a version to give them up")
}

// ErrSandboxVolumeRWAttached is a fork or checkpoint of a session holding
// a named volume read-write, or reading one that had no version: only
// read-only versions carry over (ADR-20261209094558 §2.5).
func ErrSandboxVolumeRWAttached() *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeRWAttached, "Sandbox holds named volumes",
		"a fork or checkpoint carries read-only volume versions only; this session writes a named volume, or reads one that had no version")
}

// ErrSandboxVolumeVersionBehind is a resume of a session whose written
// volume's newest copy is on a node that has not taken the resume back.
func ErrSandboxVolumeVersionBehind() *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxVolumeVersionBehind, "Sandbox volume copy unavailable",
		SandboxVolumeVersionBehindMessage)
}

// SandboxVolumeVersionBehindMessage says what a session refused with
// sandbox_volume_version_behind can do.
const SandboxVolumeVersionBehindMessage = "this session writes a named volume whose newest copy is only on the node it paused on, " +
	"and that node has not come back. Resume with accept_older_volume_versions (gregale sandbox session resume <id> " +
	"--accept-older-volume-versions) to boot from the newest stored version without the session's memory, losing what it " +
	"wrote since that version; or wait for the node, or delete the session"

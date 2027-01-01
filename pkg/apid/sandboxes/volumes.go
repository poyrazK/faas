package sandboxes

// adr: 20261209094558 §2 — named volumes: an account's volumes apart from
// any session. A create attaches them: read-write takes the writer lease
// (one session at a time), read-only a stored version, fixed at create.
// vmmd prepares and mounts them; apid only admits.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxVolumeListMax bounds a volume or version listing.
const sandboxVolumeListMax = 500

// VolumeStore keeps named volumes.
type VolumeStore interface {
	CreateSandboxNamedVolume(ctx context.Context, a agentstore.SandboxNamedVolumeCreate) (agentstore.SandboxNamedVolume, error)
	SandboxNamedVolume(ctx context.Context, accountID, ref string) (agentstore.SandboxNamedVolume, error)
	SandboxNamedVolumes(ctx context.Context, accountID string, limit int) ([]agentstore.SandboxNamedVolume, error)
	SandboxNamedVolumeVersions(ctx context.Context, accountID, ref string, limit int) ([]agentstore.SandboxNamedVolumeVersion, error)
	GrowSandboxNamedVolume(ctx context.Context, accountID, ref string, sizeGB int) (agentstore.SandboxNamedVolume, error)
	DeleteSandboxNamedVolume(ctx context.Context, accountID, ref string) (string, error)
	RequestSandboxNamedVolumeVersion(ctx context.Context, accountID, ref string) (agentstore.SandboxNamedVolume, bool, error)
}

// volumeAttachmentLister lists a session's named volumes; the caller has
// already read the session for its account.
type volumeAttachmentLister interface {
	SandboxVolumeAttachments(ctx context.Context, sessionID string) ([]agentstore.SandboxVolumeAttachment, error)
}

// sessionVolumes is the session view's named volumes (ADR-20261209094558
// §2.3), nil when the store keeps none or the session attached none.
func (h *Handler) sessionVolumes(ctx context.Context, sessionID string) ([]api.SandboxVolumeAttachment, error) {
	store, ok := h.Store.(volumeAttachmentLister)
	if !ok || !h.namedVolumesOn() {
		return nil, nil
	}
	rows, err := store.SandboxVolumeAttachments(ctx, sessionID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make([]api.SandboxVolumeAttachment, 0, len(rows))
	for _, a := range rows {
		out = append(out, api.SandboxVolumeAttachment{VolumeID: a.VolumeID, Name: a.Name, MountPath: a.MountPath, Mode: a.Mode, Version: a.VersionID})
	}
	return out, nil
}

// volumes returns the store when named volumes are on, or writes
// sandbox_unsupported.
func (h *Handler) volumes(w http.ResponseWriter) (VolumeStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(VolumeStore)
	if !ok || !h.namedVolumesOn() {
		api.WriteProblem(w, namedVolumesUnsupported())
		return nil, false
	}
	return store, true
}

func (h *Handler) namedVolumesOn() bool { return h.Persistent && h.NamedVolumes }

// capabilityOn reports a product capability's flag for acct (on without a
// gate). r carries the organization the request acts under, which a flag may
// name; nil, as for background work, decides by account and plan alone.
func (h *Handler) capabilityOn(r *http.Request, acct state.Account, capability string) bool {
	return h.CapabilityOn == nil || h.CapabilityOn(r, acct, capability)
}

// Product capabilities a create asks for (pkg/productcap).
const (
	checkpointsCapability     = "sandbox-checkpoints"
	namedVolumesCapability    = "sandbox-named-volumes"
	codeInterpreterCapability = "sandbox-code-interpreter"
	ubuntuCapability          = "sandbox-ubuntu"

	privateNetworkingCapability = "sandbox-private-networking"
)

func namedVolumesUnsupported() *api.Problem {
	return api.ErrSandboxUnsupported("volumes", "named sandbox volumes are not available on this platform yet")
}

// CreateVolume handles POST /v1/sandbox-volumes: an empty volume, which
// its first writer formats.
func (h *Handler) CreateVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	var body api.CreateSandboxVolumeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if prob := volumeCreateProblem(acct, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	v, err := store.CreateSandboxNamedVolume(r.Context(), agentstore.SandboxNamedVolumeCreate{AccountID: acct.ID, Name: body.Name,
		SizeGB: body.SizeGB, Labels: body.Labels, FromVersion: body.FromVersion,
		Max: api.SandboxNamedVolumesMax[acct.Plan.PlanIndex()], MaxSizeGB: api.SandboxNamedVolumeMaxGB[acct.Plan.PlanIndex()]})
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.create", body.Name, err))
		return
	}
	h.auditVolume(r.Context(), "sandbox.volume.created", v)
	httpkit.WriteJSON(w, http.StatusCreated, volumeView(v))
}

// volumeCreateProblem checks a volume's name, size, labels and the plan.
func volumeCreateProblem(acct state.Account, body api.CreateSandboxVolumeRequest) *api.Problem {
	idx := acct.Plan.PlanIndex()
	switch maxGB := api.SandboxNamedVolumeMaxGB[idx]; {
	case api.SandboxNamedVolumesMax[idx] == 0:
		return api.ErrAgentLimit(acct.Plan, "SandboxNamedVolumesMax", 0, 1)
	case !api.ValidSandboxVolumeName(body.Name):
		return api.ErrValidation("name must be 1-63 lowercase letters, digits and inner hyphens")
	case body.SizeGB < 0, body.SizeGB == 0 && body.FromVersion == "":
		return api.ErrValidation("size_gb must be at least 1")
	case body.SizeGB > maxGB:
		return api.ErrAgentLimit(acct.Plan, "SandboxNamedVolumeMaxGB", maxGB, body.SizeGB)
	}
	return resourcelabels.Problem(labels.Change{Set: body.Labels}.Validate())
}

// ListVolumes handles GET /v1/sandbox-volumes, newest first.
func (h *Handler) ListVolumes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	vs, err := store.SandboxNamedVolumes(r.Context(), acct.ID, sandboxVolumeListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.volume.list", err))
		return
	}
	out := api.SandboxVolumeList{Items: make([]api.SandboxVolume, 0, len(vs))}
	for _, v := range vs {
		out.Items = append(out.Items, volumeView(v))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetVolume handles GET /v1/sandbox-volumes/{id}; the id may be the name.
func (h *Handler) GetVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	v, err := store.SandboxNamedVolume(r.Context(), acct.ID, ref)
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.read", ref, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, volumeView(v))
}

// ListVolumeVersions handles GET /v1/sandbox-volumes/{id}/versions.
func (h *Handler) ListVolumeVersions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	vs, err := store.SandboxNamedVolumeVersions(r.Context(), acct.ID, ref, sandboxVolumeListMax)
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.versions", ref, err))
		return
	}
	out := api.SandboxVolumeVersionList{Items: make([]api.SandboxVolumeVersion, 0, len(vs))}
	for _, v := range vs {
		out.Items = append(out.Items, versionView(v))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GrowVolume handles PATCH /v1/sandbox-volumes/{id} {size_gb}: a volume
// grows while no session writes it, and never shrinks. Its next writer
// grows the filesystem.
func (h *Handler) GrowVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	var body api.GrowSandboxVolumeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if maxGB := api.SandboxNamedVolumeMaxGB[acct.Plan.PlanIndex()]; body.SizeGB > maxGB {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxNamedVolumeMaxGB", maxGB, body.SizeGB))
		return
	}
	ref := r.PathValue("id")
	v, err := store.GrowSandboxNamedVolume(r.Context(), acct.ID, ref, body.SizeGB)
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.grow", ref, err))
		return
	}
	h.auditVolume(r.Context(), "sandbox.volume.grown", v)
	httpkit.WriteJSON(w, http.StatusOK, volumeView(v))
}

// RequestVolumeVersion handles POST /v1/sandbox-volumes/{id}/versions
// (ADR-20261209094558 §2.3): the writer's node syncs the guest and stores a
// version now, so readers can start on it without waiting for the next
// periodic one. 202 with version_requested_at set; poll the volume until
// latest_version is newer. Without a writer the newest version already is
// the volume's state: 200.
func (h *Handler) RequestVolumeVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	v, requested, err := store.RequestSandboxNamedVolumeVersion(r.Context(), acct.ID, ref)
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.version", ref, err))
		return
	}
	if !requested {
		httpkit.WriteJSON(w, http.StatusOK, volumeView(v))
		return
	}
	h.auditVolume(r.Context(), "sandbox.volume.version_requested", v)
	httpkit.WriteJSON(w, http.StatusAccepted, volumeView(v))
}

// DeleteVolume handles DELETE /v1/sandbox-volumes/{id}, refused while a
// live session attaches the volume.
func (h *Handler) DeleteVolume(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.volumes(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	v, err := store.SandboxNamedVolume(r.Context(), acct.ID, ref)
	if err == nil {
		_, err = store.DeleteSandboxNamedVolume(r.Context(), acct.ID, v.ID)
	}
	if err != nil {
		api.WriteProblem(w, h.volumeProblem(acct, "sandbox.volume.delete", ref, err))
		return
	}
	h.auditVolume(r.Context(), "sandbox.volume.deleted", v)
	w.WriteHeader(http.StatusNoContent)
}

// validVolumes checks a create's attachments: the flag, the plan's count,
// each mode and mount path, and that no two nest or name one volume.
func (h *Handler) validVolumes(acct state.Account, a *agentstore.SandboxAdmission, in []api.SandboxVolumeAttach) *api.Problem {
	if len(in) == 0 {
		return nil
	}
	plan := acct.Plan
	if !h.namedVolumesOn() || !h.capabilityOn(nil, acct, namedVolumesCapability) {
		return namedVolumesUnsupported()
	}
	if maxN := api.SandboxVolumeAttachMax[plan.PlanIndex()]; len(in) > maxN {
		return api.ErrAgentLimit(plan, "SandboxVolumeAttachMax", maxN, len(in))
	}
	out := make([]agentstore.SandboxVolumeAttach, 0, len(in))
	for i, v := range in {
		mode := v.Mode
		if mode == "" {
			mode = api.SandboxVolumeModeRW
		}
		switch {
		case v.Volume == "":
			return api.ErrValidation("each volume names a volume by id or name")
		case mode != api.SandboxVolumeModeRW && mode != api.SandboxVolumeModeRO:
			return api.ErrValidation("a volume's mode is rw or ro")
		case mode == api.SandboxVolumeModeRW && v.Version != "":
			return api.ErrValidation("a read-write volume attaches its newest copy; version goes with mode ro")
		}
		if detail := api.SandboxVolumeMountPathProblem(v.MountPath); detail != "" {
			return api.ErrValidation(detail)
		}
		for _, prev := range in[:i] {
			if api.SandboxVolumeMountsNest(prev.MountPath, v.MountPath) {
				return api.ErrValidation("two volumes cannot mount on or inside each other: " + prev.MountPath + " and " + v.MountPath)
			}
			if prev.Volume == v.Volume {
				return api.ErrValidation("a session attaches a volume once: " + v.Volume)
			}
		}
		out = append(out, agentstore.SandboxVolumeAttach{Volume: v.Volume, MountPath: v.MountPath, Mode: mode, Version: v.Version})
	}
	a.Volumes = out
	return nil
}

// batchVolumesProblem refuses a batch whose sessions would all write one
// volume: a volume has one writer.
func batchVolumesProblem(count int, in []api.SandboxVolumeAttach) *api.Problem {
	if count < 2 {
		return nil
	}
	for _, v := range in {
		if v.Mode == "" || v.Mode == api.SandboxVolumeModeRW {
			return api.ErrValidation("a batch attaches volumes read-only only: a volume has one writer at a time")
		}
	}
	return nil
}

// volumeProblem maps named volume store errors for the volume routes.
func (h *Handler) volumeProblem(acct state.Account, operation, ref string, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNamedVolumeExists) {
		return api.ErrSandboxVolumeExists(ref)
	}
	return h.problem(acct, operation, err)
}

// namedVolumeStoreProblem maps the named volume errors any create or volume
// route may meet, or returns nil.
func namedVolumeStoreProblem(err error) *api.Problem {
	var inUse *agentstore.NamedVolumeInUseError
	switch {
	case errors.As(err, &inUse) && inUse.Checkpoints > 0:
		return api.ErrSandboxVolumeCheckpointed(inUse.Volume, inUse.Checkpoints)
	case errors.As(err, &inUse) && inUse.Apps > 0:
		return api.ErrSandboxVolumeReadByApps(inUse.Volume, inUse.Apps)
	case errors.As(err, &inUse) && inUse.Jobs > 0:
		return api.ErrSandboxVolumeUsedByJobs(inUse.Volume, inUse.Jobs)
	case errors.As(err, &inUse) && inUse.JobRun != "":
		return api.ErrSandboxVolumeWrittenByJob(inUse.Volume, inUse.JobRun)
	case errors.As(err, &inUse):
		return api.ErrSandboxVolumeInUse(inUse.Volume, inUse.Writer)
	case errors.Is(err, agentstore.ErrNamedVolumeNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeNotFound, "Sandbox volume not found",
			"the account has no such sandbox volume; list them with GET /v1/sandbox-volumes")
	case errors.Is(err, agentstore.ErrNamedVolumeVersionNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeVersionNotFound, "Sandbox volume version not found",
			"the volume has no stored version of that ID; list them with GET /v1/sandbox-volumes/{id}/versions")
	case errors.Is(err, agentstore.ErrNamedVolumeShrink):
		return api.ErrValidation("a sandbox volume never shrinks")
	case errors.Is(err, agentstore.ErrSandboxVolumeAttached):
		return api.ErrSandboxVolumeRWAttached()
	case errors.Is(err, agentstore.ErrNamedVolumeCopying):
		return api.ErrSandboxVolumeCopying()
	case errors.Is(err, agentstore.ErrNamedVolumeUploading):
		return api.ErrSandboxVolumeUploading()
	case errors.Is(err, agentstore.ErrNamedVolumeUnsaved):
		return api.ErrSandboxVolumeUnsaved()
	case errors.Is(err, agentstore.ErrNamedVolumeTwice):
		return api.ErrValidation("a session attaches a volume once; two of its volumes name the same one, by name and by ID")
	case errors.Is(err, agentstore.ErrNamedVolumeNoVersion):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxVolumeVersionNotFound, "Sandbox volume has no version",
			"a persistent session reads a stored version, and this volume has none yet; attach it read-write, or publish a version first")
	case errors.Is(err, agentstore.ErrSandboxCheckpointVolumeGone):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxVolumeNotFound, "Sandbox volume not found",
			"a named volume this checkpoint's sessions attach was deleted; save a new checkpoint")
	}
	return nil
}

func volumeView(v agentstore.SandboxNamedVolume) api.SandboxVolume {
	out := api.SandboxVolume{ID: v.ID, Name: v.Name, SizeGB: v.SizeGB, WriterSandboxID: v.WriterSessionID, WriterJobRunID: v.WriterJobRunID,
		VersionRequestedAt: v.VersionRequestedAt, CopyFromVersion: v.CopyFromVersionID, PendingUploads: v.PendingUploads, StoredBytes: v.StoredBytes,
		Labels: v.Labels, CreatedAt: v.CreatedAt}
	if v.LatestVersion != nil {
		lv := versionView(*v.LatestVersion)
		out.LatestVersion = &lv
	}
	return out
}

func versionView(v agentstore.SandboxNamedVolumeVersion) api.SandboxVolumeVersion {
	return api.SandboxVolumeVersion{ID: v.ID, State: v.State, Reason: v.Reason, SandboxID: v.SessionID, JobRunID: v.JobRunID, SizeBytes: v.SizeBytes,
		CreatedAt: v.CreatedAt, StoredAt: v.StoredAt}
}

func (h *Handler) auditVolume(ctx context.Context, action string, v agentstore.SandboxNamedVolume) {
	if h.Audit != nil {
		h.Audit(ctx, action, v.AccountID, map[string]any{"volume_id": v.ID, "volume": v.Name, "size_gb": v.SizeGB})
	}
}

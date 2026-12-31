package mcpmanagement

// Sandbox checkpoints and named volumes (ADR-20261209094558): a checkpoint
// keeps a session's memory and disk until deleted and starts any number of
// sessions; a named volume is storage sessions share, one writer at a time
// or many readers of a stored version.

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

type createSandboxCheckpointArgs struct {
	SandboxID string            `json:"sandbox_id" jsonschema:"Running session to checkpoint"`
	Name      string            `json:"name" jsonschema:"Checkpoint name: lowercase letters, digits and hyphens"`
	Labels    map[string]string `json:"labels,omitempty" jsonschema:"Labels for the checkpoint"`
}

type sandboxCheckpointArgs struct {
	Name string `json:"name" jsonschema:"Checkpoint name or ID"`
}

type startSandboxCheckpointArgs struct {
	Name string `json:"name" jsonschema:"Ready checkpoint name or ID"`
	// Name is the checkpoint's, so the sessions' is SessionName.
	SessionName string            `json:"session_name,omitempty" jsonschema:"Name of the session among the account's open ones; with count, name-1, name-2 and so on. A taken name starts none"`
	Count       int               `json:"count,omitempty" jsonschema:"Sessions to start, 1 (default) to the plan's SandboxForkMax; all or none start"`
	Kind        string            `json:"kind,omitempty" jsonschema:"Kind of the sessions: ephemeral (default) or persistent"`
	Labels      map[string]string `json:"labels,omitempty" jsonschema:"Labels for the sessions; default the checkpoint's"`
}

type createSandboxVolumeArgs struct {
	Name   string            `json:"name" jsonschema:"Volume name: lowercase letters, digits and hyphens"`
	SizeGB int               `json:"size_gb,omitempty" jsonschema:"Size in GB within the plan's limit; with from_version, default and minimum the source's"`
	Labels map[string]string `json:"labels,omitempty" jsonschema:"Labels for the volume"`
	// FromVersion copies another volume's stored version (ADR-20261209094558 §2.4).
	FromVersion string `json:"from_version,omitempty" jsonschema:"Create it from a stored version of another volume; it attaches once copy_from_version clears"`
}

type sandboxVolumeArgs struct {
	Name string `json:"name" jsonschema:"Volume name or ID"`
}

// sandboxVolumeAttachArg is one named volume gregale_create_sandbox attaches.
type sandboxVolumeAttachArg struct {
	Volume    string `json:"volume" jsonschema:"Named volume name or ID"`
	MountPath string `json:"mount_path" jsonschema:"Absolute guest path, such as /data"`
	Mode      string `json:"mode,omitempty" jsonschema:"rw (default; the volume's one writer) or ro (reads a stored version)"`
	Version   string `json:"version,omitempty" jsonschema:"For ro: the version to read; default the newest"`
}

// sandboxSubCapability gates the checkpoint and volume tools on their own
// capabilities (children of agents, so hidden with it too): apid hides each
// while its flag or its FAAS_SANDBOX_* switch is off (ADR-20261209094558).
var sandboxSubCapability = map[string]string{
	"gregale_create_sandbox_checkpoint":    "sandbox-checkpoints",
	"gregale_list_sandbox_checkpoints":     "sandbox-checkpoints",
	"gregale_get_sandbox_checkpoint":       "sandbox-checkpoints",
	"gregale_start_sandbox_checkpoint":     "sandbox-checkpoints",
	"gregale_delete_sandbox_checkpoint":    "sandbox-checkpoints",
	"gregale_create_sandbox_volume":        "sandbox-named-volumes",
	"gregale_list_sandbox_volumes":         "sandbox-named-volumes",
	"gregale_get_sandbox_volume":           "sandbox-named-volumes",
	"gregale_list_sandbox_volume_versions": "sandbox-named-volumes",
	"gregale_publish_sandbox_volume":       "sandbox-named-volumes",
	"gregale_delete_sandbox_volume":        "sandbox-named-volumes",
	"gregale_rollback_sandbox_volume":      "sandbox-named-volumes",
	"gregale_list_sandbox_volume_files":    "sandbox-named-volumes",
	"gregale_read_sandbox_volume_file":     "sandbox-named-volumes",
	"gregale_write_sandbox_volume_file":    "sandbox-named-volumes",
	"gregale_get_sandbox_volume_upload":    "sandbox-named-volumes",
	"gregale_edit_sandbox_volume_files":    "sandbox-named-volumes",
	"gregale_diff_sandbox_volume":          "sandbox-named-volumes",
}

func registerSandboxCheckpoints(s *mcp.Server, m *management) {
	register(s, m, "gregale_list_sandbox_checkpoints", "List this account's sandbox checkpoints, newest first, with state and stored bytes.", m.listSandboxCheckpoints)
	register(s, m, "gregale_get_sandbox_checkpoint", "Read one sandbox checkpoint: state (saving, ready or failed), source session, shape and stored bytes.", m.getSandboxCheckpoint)
	register(s, m, "gregale_list_sandbox_volumes", "List this account's named sandbox volumes with size, current writer and stored bytes.", m.listSandboxVolumes)
	register(s, m, "gregale_get_sandbox_volume", "Read one named sandbox volume: size, current writer session, newest stored version and stored bytes.", m.getSandboxVolume)
	register(s, m, "gregale_list_sandbox_volume_versions", "List a named sandbox volume's stored versions, newest first. Pin one with a read-only attach in gregale_create_sandbox.", m.listSandboxVolumeVersions)
	registerSandboxVolumeFiles(s, m)
	registerTool(s, m, "gregale_create_sandbox_checkpoint", "Capture a running sandbox session's memory and disk once as a named checkpoint. It saves in the background: read it with gregale_get_sandbox_checkpoint until ready. It lives until deleted and bills for its stored GB-months.", false, m.createSandboxCheckpoint)
	registerTool(s, m, "gregale_start_sandbox_checkpoint", "Start sessions from a ready sandbox checkpoint, each from its memory and disk. All or none start; each bills as a session.", false, m.startSandboxCheckpoint)
	registerTool(s, m, "gregale_delete_sandbox_checkpoint", "Delete a sandbox checkpoint and its stored memory and disk. Sessions started from it keep running.", false, m.deleteSandboxCheckpoint)
	registerTool(s, m, "gregale_create_sandbox_volume", "Create a named sandbox volume, empty or from another volume's stored version (from_version). Attach it with volumes in gregale_create_sandbox: one session writes it at a time, any number read a stored version.", false, m.createSandboxVolume)
	registerTool(s, m, "gregale_publish_sandbox_volume", "Have a named sandbox volume's writer session sync and store a version now, so readers can start on it without waiting for the next periodic one. While version_requested_at is set the version is being taken: read the volume with gregale_get_sandbox_volume until it is gone. A volume without a writer answers with its newest version.", false, m.publishSandboxVolume)
	registerTool(s, m, "gregale_delete_sandbox_volume", "Delete a named sandbox volume and every stored version. Refused while a live session attaches it.", false, m.deleteSandboxVolume)
}

func (m *management) createSandboxCheckpoint(ctx context.Context, a createSandboxCheckpointArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	if a.Name == "" {
		return nil, invalid("invalid_argument", "name is required")
	}
	k, err := m.client.CreateSandboxCheckpoint(ctx, a.SandboxID, api.CreateSandboxCheckpointRequest{Name: a.Name, Labels: a.Labels})
	if err != nil {
		return nil, err
	}
	return map[string]any{"checkpoint": k,
		"next": "It saves in the background; read it with gregale_get_sandbox_checkpoint until state is ready, then start sessions with gregale_start_sandbox_checkpoint."}, nil
}

func (m *management) listSandboxCheckpoints(ctx context.Context, _ struct{}) (any, error) {
	return m.client.ListSandboxCheckpoints(ctx)
}

func (m *management) getSandboxCheckpoint(ctx context.Context, a sandboxCheckpointArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	return m.client.GetSandboxCheckpoint(ctx, a.Name)
}

func (m *management) startSandboxCheckpoint(ctx context.Context, a startSandboxCheckpointArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	if a.Count < 0 {
		return nil, invalid("invalid_argument", "count must be at least 1")
	}
	if a.Kind != "" && a.Kind != api.SandboxKindEphemeral && a.Kind != api.SandboxKindPersistent {
		return nil, invalid("invalid_argument", "kind must be ephemeral or persistent")
	}
	res, err := m.client.StartSandboxCheckpoint(ctx, a.Name, api.StartSandboxCheckpointRequest{Name: a.SessionName, Count: a.Count, Kind: a.Kind, Labels: a.Labels})
	if err != nil {
		return nil, err
	}
	sessions := make([]sandboxView, 0, len(res.Sessions))
	for _, sb := range res.Sessions {
		m.cacheSandboxToken(sb)
		sessions = append(sessions, projectSandbox(sb))
	}
	return map[string]any{"checkpoint": a.Name, "sessions": sessions,
		"next": "Each session starts on its own; read one with gregale_get_sandbox and wait_seconds before running commands in it."}, nil
}

func (m *management) deleteSandboxCheckpoint(ctx context.Context, a sandboxCheckpointArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	if err := m.client.DeleteSandboxCheckpoint(ctx, a.Name); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": a.Name}, nil
}

func (m *management) createSandboxVolume(ctx context.Context, a createSandboxVolumeArgs) (any, error) {
	if a.Name == "" || a.SizeGB < 0 || (a.SizeGB == 0 && a.FromVersion == "") {
		return nil, invalid("invalid_argument", "name and a size_gb of at least 1 (or a from_version) are required")
	}
	return m.client.CreateSandboxVolume(ctx, api.CreateSandboxVolumeRequest{Name: a.Name, SizeGB: a.SizeGB, Labels: a.Labels,
		FromVersion: a.FromVersion})
}

func (m *management) listSandboxVolumes(ctx context.Context, _ struct{}) (any, error) {
	return m.client.ListSandboxVolumes(ctx)
}

func (m *management) getSandboxVolume(ctx context.Context, a sandboxVolumeArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	return m.client.GetSandboxVolume(ctx, a.Name)
}

func (m *management) listSandboxVolumeVersions(ctx context.Context, a sandboxVolumeArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	return m.client.ListSandboxVolumeVersions(ctx, a.Name)
}

func (m *management) publishSandboxVolume(ctx context.Context, a sandboxVolumeArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	return m.client.PublishSandboxVolume(ctx, a.Name)
}

func (m *management) deleteSandboxVolume(ctx context.Context, a sandboxVolumeArgs) (any, error) {
	if err := validateSegment(a.Name, "name"); err != nil {
		return nil, err
	}
	if err := m.client.DeleteSandboxVolume(ctx, a.Name); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": a.Name}, nil
}

// sandboxVolumeAttaches turns gregale_create_sandbox's volumes into the
// create request's; apid checks names, paths and the plan.
func sandboxVolumeAttaches(in []sandboxVolumeAttachArg) ([]api.SandboxVolumeAttach, error) {
	out := make([]api.SandboxVolumeAttach, 0, len(in))
	for _, v := range in {
		mode := v.Mode
		if mode == "" {
			mode = api.SandboxVolumeModeRW
		}
		if mode != api.SandboxVolumeModeRW && mode != api.SandboxVolumeModeRO {
			return nil, invalid("invalid_argument", "a volume's mode is rw or ro")
		}
		if v.Version != "" && mode != api.SandboxVolumeModeRO {
			return nil, invalid("invalid_argument", "a volume version goes with mode ro")
		}
		out = append(out, api.SandboxVolumeAttach{Volume: v.Volume, MountPath: v.MountPath, Mode: mode, Version: v.Version})
	}
	return out, nil
}

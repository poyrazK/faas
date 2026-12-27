// Sandbox checkpoints and named volumes (ADR-20261209094558): a running
// session's memory and disk saved once for any number of sessions to start
// from, and account-owned volumes one session writes while others read a
// stored version.

/** A checkpoint of a session (ADR-20261209094558 §1). */
export type GregaleCheckpoint = {
  id: string;
  name: string;
  /** saving until the capture is in object storage, then ready; failed says why in error. */
  state: 'saving' | 'ready' | 'failed';
  error?: { code: string; message?: string };
  sourceSandboxId: string;
  labels: Record<string, string>;
  /** Bytes kept stored, metered as sandbox storage until the checkpoint is deleted. */
  storedBytes: number;
  /** The disk without the memory: sessions from it boot fresh. */
  diskOnly?: boolean;
  /** When an exit snapshot is deleted. */
  expiresAt?: string;
  /** The shape every session started from it takes. */
  shape: {
    kind: string;
    preset: string;
    image?: string;
    ramMb: number;
    vcpu?: number;
    networkMode: string;
    volumeGb?: number;
    browser?: boolean;
    docker?: boolean;
  };
  createdAt: string;
  readyAt?: string;
};

/** A named volume (ADR-20261209094558 §2). */
export type GregaleVolume = {
  id: string;
  name: string;
  sizeGb: number;
  /** The session holding the writer lease, if one does. */
  writerSandboxId?: string;
  /** Set while a version asked for with publishVolumeVersion is pending. */
  versionRequestedAt?: string;
  /** Set while a volume created from another's version is being copied. */
  copyFromVersion?: string;
  latestVersion?: GregaleVolumeVersion;
  storedBytes: number;
  labels: Record<string, string>;
  createdAt: string;
};

/** A stored version of a named volume: what read-only sessions mount. */
export type GregaleVolumeVersion = {
  id: string;
  state: string;
  /** Why it was taken: periodic, pause, requested or end. */
  reason?: string;
  sandboxId?: string;
  sizeBytes: number;
  createdAt: string;
  storedAt?: string;
};

/** A named volume a new session attaches. */
export type GregaleVolumeAttach = {
  /** The volume's name or ID. */
  volume: string;
  /** Absolute, outside the system directories, /workspace and /tmp. */
  mountPath: string;
  /** rw (default: the session takes the writer lease) or ro. */
  mode?: 'rw' | 'ro';
  /** Pins a read-only attachment to a version; the newest stored one when omitted. */
  version?: string;
};

export type CheckpointView = {
  id: string;
  name: string;
  state: GregaleCheckpoint['state'];
  error?: { code: string; message?: string };
  source_sandbox_id: string;
  labels?: Record<string, string>;
  stored_bytes: number;
  disk_only?: boolean;
  expires_at?: string;
  shape: {
    kind: string;
    preset: string;
    image?: string;
    ram_mb: number;
    vcpu?: number;
    network_mode: string;
    volume_gb?: number;
    browser?: boolean;
    docker?: boolean;
  };
  created_at: string;
  ready_at?: string;
};

export type VolumeVersionView = {
  id: string;
  state: string;
  reason?: string;
  sandbox_id?: string;
  size_bytes: number;
  created_at: string;
  stored_at?: string;
};

export type VolumeView = {
  id: string;
  name: string;
  size_gb: number;
  writer_sandbox_id?: string;
  version_requested_at?: string;
  copy_from_version?: string;
  latest_version?: VolumeVersionView;
  stored_bytes: number;
  labels?: Record<string, string>;
  created_at: string;
};

export function checkpoint(v: CheckpointView): GregaleCheckpoint {
  const s = v.shape;
  return {
    id: v.id,
    name: v.name,
    state: v.state,
    ...(v.error ? { error: v.error } : {}),
    sourceSandboxId: v.source_sandbox_id,
    labels: v.labels ?? {},
    storedBytes: v.stored_bytes,
    ...(v.disk_only ? { diskOnly: true } : {}),
    ...(v.expires_at ? { expiresAt: v.expires_at } : {}),
    shape: {
      kind: s.kind,
      preset: s.preset,
      ...(s.image ? { image: s.image } : {}),
      ramMb: s.ram_mb,
      ...(s.vcpu ? { vcpu: s.vcpu } : {}),
      networkMode: s.network_mode,
      ...(s.volume_gb ? { volumeGb: s.volume_gb } : {}),
      ...(s.browser ? { browser: true } : {}),
      ...(s.docker ? { docker: true } : {}),
    },
    createdAt: v.created_at,
    ...(v.ready_at ? { readyAt: v.ready_at } : {}),
  };
}

export function volumeVersion(v: VolumeVersionView): GregaleVolumeVersion {
  return {
    id: v.id,
    state: v.state,
    ...(v.reason ? { reason: v.reason } : {}),
    ...(v.sandbox_id ? { sandboxId: v.sandbox_id } : {}),
    sizeBytes: v.size_bytes,
    createdAt: v.created_at,
    ...(v.stored_at ? { storedAt: v.stored_at } : {}),
  };
}

export function volume(v: VolumeView): GregaleVolume {
  return {
    id: v.id,
    name: v.name,
    sizeGb: v.size_gb,
    ...(v.writer_sandbox_id ? { writerSandboxId: v.writer_sandbox_id } : {}),
    ...(v.version_requested_at ? { versionRequestedAt: v.version_requested_at } : {}),
    ...(v.copy_from_version ? { copyFromVersion: v.copy_from_version } : {}),
    ...(v.latest_version ? { latestVersion: volumeVersion(v.latest_version) } : {}),
    storedBytes: v.stored_bytes,
    labels: v.labels ?? {},
    createdAt: v.created_at,
  };
}

/** The volumes of a create request, as POST /v1/sandboxes takes them. */
export function volumesWire(volumes?: GregaleVolumeAttach[]): Record<string, string>[] | undefined {
  if (!volumes?.length) return undefined;
  return volumes.map((v) => ({
    volume: v.volume,
    mount_path: v.mountPath,
    ...(v.mode ? { mode: v.mode } : {}),
    ...(v.version ? { version: v.version } : {}),
  }));
}

/** The problem code of a resume refused because a written volume's newer copy was lost with its node. */
export const VOLUME_VERSION_BEHIND = 'sandbox_volume_version_behind';

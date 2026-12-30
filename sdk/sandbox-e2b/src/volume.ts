// Gregale only: named sandbox volumes and checkpoint management
// (ADR-20261209094558). A named volume is storage sessions share: one
// writer at a time, any number of readers of a stored version, kept until
// deleted. Attach one with Sandbox.create({ volumes: [...] }).
//
// Both are behind per-account flags and apid switches: while they are off
// for an account, calls throw UnsupportedError (or NotFoundError for a
// route the account cannot see).

import { Api, ApiError, toSandboxError } from './api.js';
import type { ConnectionOpts } from './sandbox.js';

/** A stored version of a named volume. */
export type VolumeVersionInfo = {
  id: string;
  state: string;
  reason?: string;
  sandbox_id?: string;
  size_bytes: number;
  created_at: string;
  stored_at?: string;
};

/** A named volume as GET /v1/sandbox-volumes/{name} answers it. */
export type VolumeInfo = {
  id: string;
  name: string;
  size_gb: number;
  /** The session holding the writer lease, if any. */
  writer_sandbox_id?: string;
  /** Set while a requested version is being taken. */
  version_requested_at?: string;
  /** Set while the volume is still being copied from another's version. */
  copy_from_version?: string;
  latest_version?: VolumeVersionInfo;
  stored_bytes: number;
  labels?: Record<string, string>;
  created_at: string;
};

export type VolumeCreateOpts = ConnectionOpts & {
  /** Size in GB within the plan's SandboxNamedVolumeMaxGB. */
  sizeGb?: number;
  metadata?: Record<string, string>;
  /** Copy a stored version of another volume. */
  fromVersion?: string;
};

const path = (name: string) => `/v1/sandbox-volumes/${encodeURIComponent(name)}`;

export async function controlCall<T>(opts: ConnectionOpts, what: string, method: string, p: string, json?: unknown): Promise<T> {
  try {
    return await new Api(opts).control<T>(method, p, { json, signal: opts.signal, timeoutMs: opts.requestTimeoutMs });
  } catch (err) {
    throw toSandboxError(err, what);
  }
}

/** Named sandbox volumes. Every method takes the volume's name or ID. */
export class Volume {
  static async create(name: string, opts: VolumeCreateOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'POST', '/v1/sandbox-volumes', {
      name,
      size_gb: opts.sizeGb,
      labels: opts.metadata,
      from_version: opts.fromVersion || undefined,
    });
  }

  static async get(name: string, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'GET', path(name));
  }

  static async list(opts: ConnectionOpts = {}): Promise<VolumeInfo[]> {
    return (await controlCall<{ items: VolumeInfo[] }>(opts, 'volumes', 'GET', '/v1/sandbox-volumes')).items;
  }

  /** The volume's stored versions, newest first. */
  static async listVersions(name: string, opts: ConnectionOpts = {}): Promise<VolumeVersionInfo[]> {
    return (await controlCall<{ items: VolumeVersionInfo[] }>(opts, `volume ${name}`, 'GET', `${path(name)}/versions`)).items;
  }

  /**
   * Has the writer session store a version now, so readers can start on it.
   * While version_requested_at is set the version is being taken.
   */
  static async publish(name: string, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'POST', `${path(name)}/versions`, {});
  }

  /** Grows the volume to sizeGb; it never shrinks. */
  static async grow(name: string, sizeGb: number, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'PATCH', path(name), { size_gb: sizeGb });
  }

  /** Deletes the volume and every stored version; false when there is none. */
  static async delete(name: string, opts: ConnectionOpts = {}): Promise<boolean> {
    return await deleted(opts, path(name), `volume ${name}`);
  }
}

/** Deletes a resource; false on 404. */
export async function deleted(opts: ConnectionOpts, p: string, what: string): Promise<boolean> {
  try {
    await new Api(opts).control<void>('DELETE', p, { signal: opts.signal, timeoutMs: opts.requestTimeoutMs });
    return true;
  } catch (err) {
    // A route hidden by the account's flag is also a 404, with another code.
    if (err instanceof ApiError && (err.code === 'sandbox_checkpoint_not_found' || err.code === 'sandbox_volume_not_found')) return false;
    throw toSandboxError(err, what);
  }
}

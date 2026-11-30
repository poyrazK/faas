/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresHealth } from './ManagedPostgresHealth.js';
import type { ManagedPostgresRestoreDrillRun } from './ManagedPostgresRestoreDrillRun.js';
import type { ManagedPostgresRestoreRange } from './ManagedPostgresRestoreRange.js';
import type { ManagedPostgresRestoreReadiness } from './ManagedPostgresRestoreReadiness.js';
import type { ManagedPostgresRestoreVerification } from './ManagedPostgresRestoreVerification.js';
/**
 * Managed PostgreSQL metadata. Provider IDs and credentials are never returned.
 */
export type ManagedPostgresDatabase = {
  health?: ManagedPostgresHealth;
  id: string;
  name: string;
  region: string;
  postgres_major: number;
  service_class: 'development' | 'burstable' | 'production';
  availability: 'single_zone' | 'high_availability';
  scale_to_zero: boolean;
  /**
   * Seconds a scale-to-zero database stays up after its last activity; absent for an always-on database.
   */
  suspend_timeout_seconds?: number;
  /**
   * True when the database has its own suspend timeout rather than the platform default.
   */
  suspend_timeout_custom?: boolean;
  /**
   * True when the database starts when an app bound to it wakes.
   */
  wake_with_app?: boolean;
  storage_limit_bytes: number;
  /**
   * Configured point-in-time restore window in seconds.
   */
  restore_window_seconds: number;
  restore_source_database_id?: string | null;
  restore_point_in_time?: string | null;
  /**
   * True for a branch created by a masked logical copy.
   */
  masked_branch?: boolean;
  state: 'provisioning' | 'ready' | 'updating' | 'deleting' | 'failed' | 'deleted';
  last_error_code?: string | null;
  created_at: string;
  updated_at: string;
  deleted_at?: string | null;
  /**
   * Set while the database's delete is scheduled: it can be undeleted until then, and is purged after.
   */
  restorable_until?: string;
  /**
   * Set while a restored database is one past the plan's database limit. It becomes an ordinary database once the account has room; otherwise its delete is scheduled at this time.
   */
  restore_slot_until?: string;
  /**
   * Set on a database restored with ttl_seconds. Its bindings are revoked and it is purged at this time.
   */
  expires_at?: string;
  /**
   * Set while the plan no longer includes this database, for example after a subscription ended, and it is suspended: database_limit when it ranks past the plan's database limit (oldest databases are kept), service_class when the plan does not include its class. Its data is kept. Upgrading, deleting a database or resizing to an included class resumes it.
   */
  plan_excess?: 'database_limit' | 'service_class';
  /**
   * Set while the platform stops this database's compute and refuses its connections although its state is ready: compute_ceiling once the account used its monthly compute ceiling; egress once this database sent its own monthly egress allowance (500 GB); inactive while the account is suspended; plan_excess (see plan_excess); preview for a PR preview database once the account used 80% of its compute. Its data is kept. Omitted while nothing holds it; the platform applies a change within a few minutes.
   */
  hold?: 'compute_ceiling' | 'egress' | 'inactive' | 'plan_excess' | 'preview';
  /**
   * A database detail read can report observed retention bounds. This field falls back to configured bounds when retention is unknown.
   */
  restore_range?: ManagedPostgresRestoreRange;
  restore_readiness?: ManagedPostgresRestoreReadiness;
  latest_restore_verification?: ManagedPostgresRestoreVerification;
  /**
   * Latest successful drill of the current source data identity, when available on a single-database read.
   */
  latest_restore_drill?: ManagedPostgresRestoreDrillRun;
  /**
   * Most recently recorded drill attempt for the current source data identity, including pending or failed attempts.
   */
  latest_restore_drill_attempt?: ManagedPostgresRestoreDrillRun;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseRestoreSwitchBinding } from './DatabaseRestoreSwitchBinding.js';
import type { DatabaseRestoreSwitchCapacity } from './DatabaseRestoreSwitchCapacity.js';
import type { DatabaseRestoreSwitchRehearsal } from './DatabaseRestoreSwitchRehearsal.js';
import type { ManagedPostgresRestoreReadiness } from './ManagedPostgresRestoreReadiness.js';
import type { ReleaseDatabaseRef } from './ReleaseDatabaseRef.js';
/**
 * Proposed PostgreSQL restore and app switch based on current metadata. No resources are reserved.
 */
export type DatabaseRestoreSwitchPreview = {
  app: string;
  app_id: string;
  scope: string;
  serving_deployment_id?: string;
  source_database: ReleaseDatabaseRef;
  target_name: string;
  point_in_time: string;
  status: 'ready' | 'blocked' | 'unknown';
  code: string;
  detail: string;
  restore_readiness?: ManagedPostgresRestoreReadiness;
  bindings: Array<DatabaseRestoreSwitchBinding>;
  /**
   * Other apps with bindings that stay on the source.
   */
  other_app_count: number;
  /**
   * Names of other apps the caller can read.
   */
  other_app_names?: Array<string>;
  /**
   * Bindings of the selected app in other scopes that stay on the source.
   */
  other_scope_binding_count: number;
  downtime: string;
  post_restore_writes: string;
  database_capacity?: DatabaseRestoreSwitchCapacity;
  /**
   * Review hash to pass back when applying the same switch.
   */
  plan_hash?: string;
  plan_expires_at?: string;
  next_action?: string;
  rehearsal?: DatabaseRestoreSwitchRehearsal;
};


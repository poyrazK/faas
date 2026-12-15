/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryItem } from './ManagedPostgresRecoveryItem.js';
/**
 * Recovery verdicts for the databases visible in the selected workspace.
 */
export type ManagedPostgresRecoveryReport = {
  evaluated_at: string;
  max_age_seconds: number;
  needs_attention_count: number;
  /**
   * Databases needing attention first, then sorted by name and ID within each group.
   */
  items: Array<ManagedPostgresRecoveryItem>;
};


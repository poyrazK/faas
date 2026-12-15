/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ManagedPostgresRecoveryItem } from './ManagedPostgresRecoveryItem.js';
/**
 * The recovery verdict, timestamp and recommended read-only action for a database.
 */
export type ManagedPostgresRecoveryBrief = {
  evaluated_at: string;
  max_age_seconds: number;
  database: ManagedPostgresRecoveryItem;
  action?: ManagedPostgresRecoveryAction;
};


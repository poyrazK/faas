/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRowCheck } from './ManagedPostgresRestoreDrillRowCheck.js';
/**
 * Proposes replacement checks without changing the active schedule.
 */
export type PreviewManagedPostgresRestoreDrillScheduleUpdateRequest = {
  /**
   * Proposed cadence in seconds. Omit to preserve the current cadence.
   */
  every_seconds?: number;
  checks: Array<ManagedPostgresRestoreDrillRowCheck>;
};


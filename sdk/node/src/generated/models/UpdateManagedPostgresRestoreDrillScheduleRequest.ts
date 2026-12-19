/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRowCheck } from './ManagedPostgresRestoreDrillRowCheck.js';
/**
 * Edits an active restore drill schedule. Supply a cadence, replacement checks with a review digest, or clear_checks true.
 */
export type UpdateManagedPostgresRestoreDrillScheduleRequest = {
  /**
   * The active schedule revision reviewed in the preview.
   */
  schedule_revision: string;
  /**
   * New cadence in seconds. Omit to preserve the current cadence.
   */
  every_seconds?: number;
  /**
   * Remove saved row checks when true.
   */
  clear_checks?: boolean;
  /**
   * Replacement named row checks. Omit clear_checks when replacing checks.
   */
  checks?: Array<ManagedPostgresRestoreDrillRowCheck>;
  /**
   * Required when replacing checks. Use the digest from the matching preview.
   */
  review_digest?: string;
};


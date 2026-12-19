/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
import type { ReleaseRecoveryRetentionSnapshot } from './ReleaseRecoveryRetentionSnapshot.js';
import type { ReleaseRecoveryValidationPeriod } from './ReleaseRecoveryValidationPeriod.js';
import type { ReleaseRecoveryValidationSegments } from './ReleaseRecoveryValidationSegments.js';
/**
 * Release recovery validation.
 */
export type ReleaseRecoveryValidation = {
  /**
   * Release selected as the fix when this comparison was saved. Older evidence may retain only the activation ID.
   */
  release_id?: string;
  before: ReleaseRecoveryValidationPeriod;
  after: ReleaseRecoveryValidationPeriod;
  observation_until: string;
  saved_at: string;
  overlapping_release?: ProjectReleaseActivation;
  segments?: ReleaseRecoveryValidationSegments;
  /**
   * Saved aggregate retention comparisons keyed by segment index and then follow-up days.
   */
  retention_snapshots?: Record<string, Record<string, ReleaseRecoveryRetentionSnapshot>>;
};


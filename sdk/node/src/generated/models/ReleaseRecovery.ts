/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
import type { ReleaseRecoveryValidation } from './ReleaseRecoveryValidation.js';
import type { ReleaseRecoveryValidationAssessment } from './ReleaseRecoveryValidationAssessment.js';
import type { ReleaseRecoveryValidationTarget } from './ReleaseRecoveryValidationTarget.js';
/**
 * Release recovery.
 */
export type ReleaseRecovery = {
  /**
   * Fixed cohort ID.
   */
  id: string;
  review_id: string;
  name: string;
  captured_at: string;
  /**
   * Number of accounts captured in the fixed cohort.
   */
  accounts: number;
  /**
   * Captured next-event path.
   */
  path: string;
  /**
   * One-based step before the missed step.
   */
  step: number;
  /**
   * Event on the missed step of the original saved funnel.
   */
  recovery_event: string;
  segment_index?: number;
  fix?: ProjectReleaseActivation;
  validation?: ReleaseRecoveryValidation;
  validation_target?: ReleaseRecoveryValidationTarget;
  validation_assessment?: ReleaseRecoveryValidationAssessment;
  /**
   * Full entry days per period for the selected fix.
   */
  validation_window_days?: 1 | 3 | 7;
};


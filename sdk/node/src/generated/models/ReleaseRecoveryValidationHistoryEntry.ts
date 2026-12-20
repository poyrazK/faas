/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryValidation } from './ReleaseRecoveryValidation.js';
import type { ReleaseRecoveryValidationAssessment } from './ReleaseRecoveryValidationAssessment.js';
import type { ReleaseRecoveryValidationTarget } from './ReleaseRecoveryValidationTarget.js';
/**
 * Release recovery validation history entry.
 */
export type ReleaseRecoveryValidationHistoryEntry = {
  /**
   * The fix release activation measured by this comparison.
   */
  activation_id: string;
  /**
   * Full entry days in each period.
   */
  window_days: 1 | 3 | 7;
  validation: ReleaseRecoveryValidation;
  target?: ReleaseRecoveryValidationTarget;
  assessment?: ReleaseRecoveryValidationAssessment;
};


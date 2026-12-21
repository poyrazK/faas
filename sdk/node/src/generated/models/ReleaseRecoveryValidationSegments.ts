/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryValidationSegment } from './ReleaseRecoveryValidationSegment.js';
/**
 * Release recovery validation segments.
 */
export type ReleaseRecoveryValidationSegments = {
  /**
   * Entry event property used by the saved release review.
   */
  property: string;
  /**
   * Segments ordered by largest increase in drop-off first. Segments missing a rate follow the measured changes.
   */
  rows: Array<ReleaseRecoveryValidationSegment>;
};


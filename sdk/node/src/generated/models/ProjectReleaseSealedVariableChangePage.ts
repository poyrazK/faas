/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseSealedVariableChange } from './ProjectReleaseSealedVariableChange.js';
/**
 * Recorded shared sealed variable changes after the baseline through the target, newest first.
 */
export type ProjectReleaseSealedVariableChangePage = {
  coverage: 'complete' | 'partial' | 'unavailable';
  /**
   * Earliest time covered by the journal for this environment.
   */
  recording_started_at?: string;
  items: Array<ProjectReleaseSealedVariableChange>;
  /**
   * Pass as sealed_before for the next page with the same selected activation pair.
   */
  next_before?: string;
};


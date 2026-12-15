/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseSealedVariableActivity } from './ProjectReleaseSealedVariableActivity.js';
/**
 * Sealed variable activity across the pinned activation window. Contains only journal metadata.
 */
export type ProjectReleaseSealedVariableSummary = {
  coverage: 'complete' | 'partial' | 'unavailable';
  recording_started_at?: string;
  /**
   * Total distinct keys with recorded activity in the window.
   */
  key_count: number;
  /**
   * Up to 100 keys ordered by latest recorded change, newest first, then by key.
   */
  items: Array<ProjectReleaseSealedVariableActivity>;
};


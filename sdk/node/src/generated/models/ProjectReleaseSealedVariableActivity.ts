/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Recorded additions, rotations, and removals for a sealed key, with its latest operation.
 */
export type ProjectReleaseSealedVariableActivity = {
  key: string;
  additions: number;
  rotations: number;
  removals: number;
  latest_operation: 'added' | 'rotated' | 'removed';
  latest_recorded_at: string;
  /**
   * Key lifecycle confirmed by the journal across the full comparison window.
   */
  lifecycle?: 'added' | 'removed' | 'added_then_removed' | 'removed_then_added';
};


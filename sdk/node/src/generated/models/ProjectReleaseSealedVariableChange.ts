/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Metadata about a committed shared sealed variable change.
 */
export type ProjectReleaseSealedVariableChange = {
  id: string;
  key: string;
  operation: 'added' | 'rotated' | 'removed';
  recorded_at: string;
};


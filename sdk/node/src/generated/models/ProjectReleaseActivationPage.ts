/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
/**
 * A newest-first page of committed release activations for an environment.
 */
export type ProjectReleaseActivationPage = {
  items: Array<ProjectReleaseActivation>;
  /**
   * Cursor for the next page of older project release activations.
   */
  next_before?: string;
};


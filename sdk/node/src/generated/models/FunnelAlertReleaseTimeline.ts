/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
/**
 * The most recent release activations and rollbacks captured for the comparison window, in chronological order.
 */
export type FunnelAlertReleaseTimeline = {
  /**
   * Start of the previous entry period (inclusive).
   */
  from: string;
  /**
   * End of the latest conversion window (exclusive).
   */
  until: string;
  activations: Array<ProjectReleaseActivation>;
  /**
   * More release changes were recorded within the window.
   */
  truncated: boolean;
};


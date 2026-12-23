/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelPeriodComparison } from './InsightFunnelPeriodComparison.js';
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
/**
 * Fully observed funnel entry periods on each side of a captured release.
 */
export type InsightFunnelReleaseComparison = {
  activation: ProjectReleaseActivation;
  comparison: InsightFunnelPeriodComparison;
  /**
   * Latest conversion deadline in the after period (exclusive).
   */
  observation_until: string;
  /**
   * The latest other release recorded within the observed periods and their conversion windows.
   */
  overlapping_release?: ProjectReleaseActivation;
};


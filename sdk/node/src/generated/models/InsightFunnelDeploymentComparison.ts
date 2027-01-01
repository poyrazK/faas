/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentTrafficChange } from './DeploymentTrafficChange.js';
import type { InsightFunnelPeriodComparison } from './InsightFunnelPeriodComparison.js';
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
/**
 * Fully observed funnel entry periods on each side of a deploy.
 */
export type InsightFunnelDeploymentComparison = {
  change: DeploymentTrafficChange;
  comparison: InsightFunnelPeriodComparison;
  /**
   * When the last entrant after the deploy ran out of time to convert (exclusive).
   */
  observation_until: string;
  /**
   * The newest other deploys of any app in the project within the observed periods.
   */
  overlapping_changes: Array<DeploymentTrafficChange>;
  /**
   * The latest project release within the observed periods.
   */
  overlapping_release?: ProjectReleaseActivation;
};


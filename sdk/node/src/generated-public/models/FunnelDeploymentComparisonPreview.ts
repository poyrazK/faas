/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FunnelDeploymentComparisonEvidence } from './FunnelDeploymentComparisonEvidence.js';
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
/**
 * A deploy comparison that can be saved as shown.
 */
export type FunnelDeploymentComparisonPreview = (FunnelDeploymentComparisonEvidence & {
  funnel: InsightFunnelRequest;
  /**
   * Server-signed capture to submit when saving this deploy comparison.
   */
  save_token?: string;
});


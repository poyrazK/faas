/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsReleaseReviewSummary } from './AnalyticsReleaseReviewSummary.js';
import type { FunnelDeploymentComparisonEvidence } from './FunnelDeploymentComparisonEvidence.js';
import type { FunnelReleaseComparisonEvidence } from './FunnelReleaseComparisonEvidence.js';
import type { InsightFunnel } from './InsightFunnel.js';
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
import type { InsightRequests } from './InsightRequests.js';
import type { RetentionReleaseEvidence } from './RetentionReleaseEvidence.js';
/**
 * Analytics release review.
 */
export type AnalyticsReleaseReview = (AnalyticsReleaseReviewSummary & {
  report_key: string;
  requested_from: string;
  query?: InsightFunnelRequest;
  funnel?: InsightFunnel;
  requests?: InsightRequests;
  retention?: RetentionReleaseEvidence;
  release_comparison?: FunnelReleaseComparisonEvidence;
  deployment_comparison?: FunnelDeploymentComparisonEvidence;
});


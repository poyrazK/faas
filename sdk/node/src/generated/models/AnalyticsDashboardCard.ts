/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsDashboardFixRetention } from './AnalyticsDashboardFixRetention.js';
import type { AnalyticsDashboardRetentionFollowUp } from './AnalyticsDashboardRetentionFollowUp.js';
import type { AnalyticsDashboardRetentionRecoveryTrend } from './AnalyticsDashboardRetentionRecoveryTrend.js';
/**
 * Analytics dashboard card.
 */
export type AnalyticsDashboardCard = ({
  report_key: string;
} | {
  fix_retention: AnalyticsDashboardFixRetention;
} | {
  retention_follow_up: AnalyticsDashboardRetentionFollowUp;
} | {
  retention_recovery_trend: AnalyticsDashboardRetentionRecoveryTrend;
});


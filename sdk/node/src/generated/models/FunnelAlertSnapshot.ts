/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FunnelAlertHistoryEntry } from './FunnelAlertHistoryEntry.js';
import type { FunnelAlertReleaseTimeline } from './FunnelAlertReleaseTimeline.js';
import type { InsightFunnelPeriodComparison } from './InsightFunnelPeriodComparison.js';
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
import type { SavedInsightAlert } from './SavedInsightAlert.js';
/**
 * The saved comparison and alert rule evaluated at a transition.
 */
export type FunnelAlertSnapshot = (FunnelAlertHistoryEntry & {
  report_name: string;
  alert: SavedInsightAlert;
  funnel: InsightFunnelRequest;
  comparison: InsightFunnelPeriodComparison;
  release_timeline?: FunnelAlertReleaseTimeline;
});


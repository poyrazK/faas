/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsDashboardCard } from './AnalyticsDashboardCard.js';
export type AnalyticsDashboardUpdateRequest = {
  /**
   * Latest dashboard revision used to guard against concurrent edits.
   */
  revision: number;
  /**
   * Replacement report order. Keeps pinned comparisons.
   */
  report_keys?: Array<string>;
  /**
   * Replacement list of reports and saved comparisons in display order.
   */
  cards?: Array<AnalyticsDashboardCard>;
};


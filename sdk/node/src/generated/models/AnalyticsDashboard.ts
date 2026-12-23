/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsDashboardCard } from './AnalyticsDashboardCard.js';
/**
 * Analytics dashboard.
 */
export type AnalyticsDashboard = {
  id: string;
  name: string;
  /**
   * Ordered keys of saved reports in this environment.
   */
  report_keys: Array<string>;
  /**
   * Complete display order when the dashboard contains a saved comparison.
   */
  cards?: Array<AnalyticsDashboardCard>;
  revision: number;
};


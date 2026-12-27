/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseReportPeriod } from './ReleaseReportPeriod.js';
/**
 * One app's share of a release report.
 */
export type ReleaseReportApp = {
  app: string;
  current: ReleaseReportPeriod;
  previous: ReleaseReportPeriod;
};


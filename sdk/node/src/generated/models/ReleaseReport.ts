/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseReportApp } from './ReleaseReportApp.js';
import type { ReleaseReportPeriod } from './ReleaseReportPeriod.js';
/**
 * How often production releases go out, how many failed and how fast they were taken back.
 */
export type ReleaseReport = {
  /**
   * Set when the report covers one app.
   */
  app?: string;
  days: number;
  from: string;
  until: string;
  current: ReleaseReportPeriod;
  previous: ReleaseReportPeriod;
  /**
   * Apps that released in either period, busiest first.
   */
  apps: Array<ReleaseReportApp>;
  /**
   * The oldest releases are missing because the account released more than one report reads.
   */
  truncated?: boolean;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightTrendPeriodSeries } from './InsightTrendPeriodSeries.js';
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
/**
 * Insight trend release comparison.
 */
export type InsightTrendReleaseComparison = {
  activation: ProjectReleaseActivation;
  before: InsightTrendPeriodSeries;
  after: InsightTrendPeriodSeries;
};


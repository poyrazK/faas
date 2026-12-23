/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelStepTiming } from './InsightFunnelStepTiming.js';
/**
 * Units and conversion of one funnel step.
 */
export type InsightFunnelStep = {
  event: string;
  units: number;
  conversion_from_first: number;
  conversion_from_previous: number;
  timing?: InsightFunnelStepTiming;
};


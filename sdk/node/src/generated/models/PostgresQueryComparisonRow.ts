/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresQueryComparisonMetrics } from './PostgresQueryComparisonMetrics.js';
export type PostgresQueryComparisonRow = {
  query_id: string;
  verdict: string;
  code: string;
  before?: PostgresQueryComparisonMetrics;
  after?: PostgresQueryComparisonMetrics;
  latency_increased?: boolean;
  call_rate_increased?: boolean;
};


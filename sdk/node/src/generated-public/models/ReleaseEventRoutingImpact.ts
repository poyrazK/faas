/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingImpactFinding } from './ReleaseEventRoutingImpactFinding.js';
/**
 * Receipt coverage and delivery impact for a production routing incident.
 */
export type ReleaseEventRoutingImpact = {
  incident_id: string;
  deployment_id: string;
  window_start: string;
  window_end: string;
  observed_at: string;
  scanned_from?: string;
  scanned_through?: string;
  coverage: 'complete' | 'partial' | 'unavailable';
  coverage_reasons?: Array<string>;
  examined_count: number;
  matched_count: number;
  missed_subscriber_count: number;
  extra_subscriber_count: number;
  unverified_count: number;
  findings: Array<ReleaseEventRoutingImpactFinding>;
};


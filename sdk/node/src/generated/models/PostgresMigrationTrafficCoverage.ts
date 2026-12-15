/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTrafficFile } from './PostgresMigrationTrafficFile.js';
/**
 * Coverage of the flagged migration files by the synthetic traffic probes.
 */
export type PostgresMigrationTrafficCoverage = {
  mode: 'all_flagged';
  probe_limit: number;
  analysis_code?: 'traffic_analysis_truncated' | 'traffic_analysis_unavailable';
  files: Array<PostgresMigrationTrafficFile>;
};


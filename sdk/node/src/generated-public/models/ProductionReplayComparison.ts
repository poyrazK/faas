/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionReplay } from './ProductionReplay.js';
/**
 * The baseline and candidate replay results for a retained production request.
 */
export type ProductionReplayComparison = {
  comparison_id: string;
  app: string;
  promotion_attempt_id: string;
  status: 'pending' | 'compared' | 'unavailable';
  fixture_sha256: string;
  baseline: ProductionReplay;
  candidate: ProductionReplay;
  release_diff_path: string;
  release_diff_command: string;
};


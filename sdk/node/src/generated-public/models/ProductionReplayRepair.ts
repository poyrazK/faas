/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionReplayComparison } from './ProductionReplayComparison.js';
/**
 * A repair review associated with a production replay comparison.
 */
export type ProductionReplayRepair = {
  comparison: ProductionReplayComparison;
  app_id: string;
  /**
   * GitHub owner and repository pinned by the replayed release.
   */
  repository: string;
  commit_sha: string;
  source_root: string;
  /**
   * Retained synthetic fixture when requested.
   */
  fixture?: Record<string, any>;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryAlertPreviewCounts } from './PostgresPromotionQueryAlertPreviewCounts.js';
import type { PostgresPromotionQueryAlertPreviewItem } from './PostgresPromotionQueryAlertPreviewItem.js';
import type { PostgresPromotionQueryAlertThresholds } from './PostgresPromotionQueryAlertThresholds.js';
/**
 * How the proposed thresholds would classify retained promotion comparisons.
 */
export type PostgresPromotionQueryAlertPreview = {
  environment_id: string;
  binding_id: string;
  database_id: string;
  from: string;
  until: string;
  baseline_source: 'saved_policy' | 'defaults';
  baseline: PostgresPromotionQueryAlertThresholds;
  proposed: PostgresPromotionQueryAlertThresholds;
  counts: PostgresPromotionQueryAlertPreviewCounts;
  /**
   * When true, counts and items cover only the newest 100 matching captures.
   */
  truncated: boolean;
  items: Array<PostgresPromotionQueryAlertPreviewItem>;
};


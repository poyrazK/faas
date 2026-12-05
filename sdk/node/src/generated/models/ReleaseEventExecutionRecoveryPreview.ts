/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryItem } from './EventRecoveryItem.js';
/**
 * Confirmed terminal handler failures eligible for replay after a release rollback.
 */
export type ReleaseEventExecutionRecoveryPreview = {
  deployment_id: string;
  restored_deployment_id: string;
  cutover_at: string;
  rollback_at: string;
  examined_count: number;
  skipped: Record<string, number>;
  executions: Array<EventRecoveryItem>;
  next_cursor?: string;
  /**
   * Selection for the eligible deliveries on this page.
   */
  selection?: string;
};


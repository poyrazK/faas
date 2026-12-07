/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryCapture } from './PostgresPromotionQueryCapture.js';
import type { ProjectEnvironmentPromotionReleaseGraphResponse } from './ProjectEnvironmentPromotionReleaseGraphResponse.js';
import type { ProjectEnvironmentPromotionStatusWorkloadResponse } from './ProjectEnvironmentPromotionStatusWorkloadResponse.js';
import type { ProjectPromotionBackupReceipt } from './ProjectPromotionBackupReceipt.js';
import type { ProjectPromotionHealth } from './ProjectPromotionHealth.js';
import type { ProjectPromotionPostgresSchemaReceipt } from './ProjectPromotionPostgresSchemaReceipt.js';
import type { ProjectPromotionPostgresWriterReceipt } from './ProjectPromotionPostgresWriterReceipt.js';
/**
 * Durable status for a project environment promotion operation.
 */
export type ProjectEnvironmentPromotionStatusResponse = {
  postgres_query_capture?: PostgresPromotionQueryCapture;
  schema_receipt?: ProjectPromotionPostgresSchemaReceipt;
  writer_receipt?: ProjectPromotionPostgresWriterReceipt;
  backup_receipt?: ProjectPromotionBackupReceipt;
  health?: ProjectPromotionHealth;
  promotion_id: string;
  project_slug: string;
  from_environment: string;
  to_environment: string;
  /**
   * Config sync was enabled for this promotion.
   */
  sync_config?: boolean;
  promotion_hash: string;
  status: 'running' | 'succeeded' | 'failed';
  error?: string;
  created_at: string;
  updated_at: string;
  completed_at?: string;
  rollback_status?: 'rolling_back' | 'rolled_back' | 'rollback_failed';
  rollback_error?: string;
  rollback_started_at?: string;
  rollback_completed_at?: string;
  verification_status?: 'pending' | 'verifying' | 'verified' | 'failed';
  verification_error?: string;
  verification_started_at?: string;
  verification_completed_at?: string;
  release_graph?: ProjectEnvironmentPromotionReleaseGraphResponse;
  workloads: Array<ProjectEnvironmentPromotionStatusWorkloadResponse>;
};


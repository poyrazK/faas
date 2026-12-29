/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBranchResponse } from './ProjectEnvironmentBranchResponse.js';
import type { ProjectEnvironmentCloneOperationResponse } from './ProjectEnvironmentCloneOperationResponse.js';
import type { ProjectEnvironmentCloneResponse } from './ProjectEnvironmentCloneResponse.js';
import type { ProjectEnvironmentDeletionPlan } from './ProjectEnvironmentDeletionPlan.js';
import type { ProjectPromotionBackupPolicy } from './ProjectPromotionBackupPolicy.js';
/**
 * Durable named environment target for a project.
 */
export type ProjectEnvironmentResponse = {
  promotion_backup_warn_before_seconds?: number;
  promotion_backup_policy?: ProjectPromotionBackupPolicy;
  id: string;
  project_id: string;
  /**
   * Project environment slug; the reserved app scope `default` cannot be used.
   */
  slug: string;
  protected: boolean;
  /**
   * How long the environment's held changes wait for a decision, when it set its own expiry.
   */
  change_expiry_minutes?: number;
  /**
   * Notification channels told about the environment's held changes.
   */
  notify_channels?: Array<string>;
  created_at: string;
  updated_at: string;
  cloned_from?: string;
  clone?: ProjectEnvironmentCloneResponse;
  clone_operation?: ProjectEnvironmentCloneOperationResponse;
  branch?: ProjectEnvironmentBranchResponse;
  deletion?: ProjectEnvironmentDeletionPlan;
};


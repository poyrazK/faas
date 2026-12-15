/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleRecoveryNextStepArgs } from './BackupScheduleRecoveryNextStepArgs.js';
/**
 * A read for the exact reviewed backup schedule and its linked recovery.
 */
export type BackupScheduleRecoveryNextStep = {
  code: 'preview_schedule_recovery' | 'poll_schedule_recovery' | 'inspect_schedule_recovery_failure' | 'recheck_promotion_backup_gates';
  /**
   * GET path scoped to this project
   */
  api_path: string;
  command_args: Array<string>;
  mcp_tool?: string;
  mcp_args?: BackupScheduleRecoveryNextStepArgs;
};


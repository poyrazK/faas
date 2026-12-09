/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupScheduleFirstRunWindowArgs } from './BackupScheduleFirstRunWindowArgs.js';
/**
 * An exact command to inspect the outcome or preview a recovery action.
 */
export type BackupScheduleFirstRunFollowUp = {
  code: 'inspect_backup_verification' | 'inspect_backup_destination' | 'inspect_backup_schedule' | 'plan_backup_refresh' | 'preview_earlier_backup_schedule';
  command_args: Array<string>;
  mcp_tool?: string;
  mcp_args?: BackupScheduleFirstRunWindowArgs;
};


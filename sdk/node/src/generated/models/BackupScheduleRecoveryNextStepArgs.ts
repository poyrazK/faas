/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The API or MCP arguments for following up a reviewed first-run recovery.
 */
export type BackupScheduleRecoveryNextStepArgs = {
  project: string;
  plan_id: string;
  database: string;
  check_promotion?: boolean;
};


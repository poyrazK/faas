/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupRefreshStatus } from './ProjectEnvironmentBackupRefreshStatus.js';
export type ProjectEnvironmentBackupBatchItem = {
  database_id: string;
  operation_id: string;
  refresh?: ProjectEnvironmentBackupRefreshStatus;
  satisfied_by_verification_id?: string;
};


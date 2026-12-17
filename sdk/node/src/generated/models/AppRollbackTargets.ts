/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppRollbackTarget } from './AppRollbackTarget.js';
/**
 * The currently serving revision and the checked rollback targets available for the app.
 */
export type AppRollbackTargets = {
  app_id: string;
  current_deployment_id: string;
  current_revision: number;
  last_healthy_deployment_id?: string;
  /**
   * Cursor for the next page of rollback candidates. Omitted when the list is exhausted.
   */
  next_before_revision?: number;
  targets: Array<AppRollbackTarget>;
};


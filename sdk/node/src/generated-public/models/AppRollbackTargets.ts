/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppRollbackTarget } from './AppRollbackTarget.js';
export type AppRollbackTargets = {
  app_id: string;
  current_deployment_id: string;
  current_revision: number;
  last_healthy_deployment_id?: string;
  targets: Array<AppRollbackTarget>;
};


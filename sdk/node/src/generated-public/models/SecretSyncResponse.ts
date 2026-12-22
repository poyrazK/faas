/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretSync } from './SecretSync.js';
import type { SecretSyncPlan } from './SecretSyncPlan.js';
import type { SecretSyncWebhook } from './SecretSyncWebhook.js';
/**
 * One sync, and the plan of the run a create, dry run or run made.
 */
export type SecretSyncResponse = {
  sync?: SecretSync;
  plan?: SecretSyncPlan;
  dry_run?: boolean;
  webhook?: SecretSyncWebhook;
};


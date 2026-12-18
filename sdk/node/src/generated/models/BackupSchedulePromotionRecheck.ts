/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BackupSchedulePromotionEnvironmentCheck } from './BackupSchedulePromotionEnvironmentCheck.js';
/**
 * Promotion backup policy verdicts re-evaluated after the recovery export.
 */
export type BackupSchedulePromotionRecheck = {
  /**
   * Blocked when a gate fails. Incomplete when a gate could not be evaluated and there is no confirmed blocker.
   */
  status: 'ready' | 'blocked' | 'incomplete';
  environments: Array<BackupSchedulePromotionEnvironmentCheck>;
};


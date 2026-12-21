/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Scope and reviewed headroom for the earlier schedule preview.
 */
export type BackupScheduleFirstRunWindowArgs = {
  project: string;
  database: string;
  window_utc: string;
  minimum_headroom_seconds?: number;
  environment_ids: Array<string>;
};


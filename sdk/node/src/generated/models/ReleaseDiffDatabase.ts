/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffDatabaseRun } from './ReleaseDiffDatabaseRun.js';
/**
 * The releases' command comparison and outcome evidence for the commands that normally run database migrations.
 */
export type ReleaseDiffDatabase = {
  /**
   * Whether the release command text changed.
   */
  changed: boolean;
  from_release_command?: string;
  to_release_command?: string;
  from_run?: ReleaseDiffDatabaseRun;
  to_run?: ReleaseDiffDatabaseRun;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresChangeFeed } from './PostgresChangeFeed.js';
/**
 * Self-managed capture staged for installation in the customer database.
 */
export type PostgresChangesPendingInstall = {
  capture_id: string;
  /**
   * Production deployment that staged this installation.
   */
  deployment_id?: string;
  queue_name: string;
  poll_interval_seconds: number;
  feeds: Array<PostgresChangeFeed>;
};


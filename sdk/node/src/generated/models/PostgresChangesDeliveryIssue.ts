/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Why captured changes cannot be delivered now, apart from the relay's own health. Absent when nothing stands in the way.
 */
export type PostgresChangesDeliveryIssue = {
  /**
   * Stable code. queue_consumer_missing: the app has no enabled, app-wide consumer of the queue.
   */
  code: string;
  /**
   * What is wrong and how to fix it.
   */
  message: string;
};


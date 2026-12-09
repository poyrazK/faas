/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The project, environment and promotion identifiers used to read a timeline.
 */
export type PostgresPromotionTimelineArguments = {
  project: string;
  environment: string;
  promotion_id: string;
  /**
   * Select the saved evidence.
   */
  saved: boolean;
  /**
   * Include per-binding counts.
   */
  by_binding: boolean;
};


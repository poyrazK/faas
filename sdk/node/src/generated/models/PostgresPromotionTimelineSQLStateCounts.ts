/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PostgresPromotionTimelineSQLStateCounts = {
  /**
   * Deadlock detected (SQLSTATE 40P01).
   */
  deadlock: number;
  /**
   * Lock unavailable (SQLSTATE 55P03).
   */
  lock_not_available: number;
  /**
   * Query canceled (SQLSTATE 57014).
   */
  query_canceled: number;
};


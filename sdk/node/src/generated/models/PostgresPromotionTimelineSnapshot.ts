/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PostgresPromotionTimelineSnapshot = {
  status: 'saved' | 'pending' | 'not_recorded' | 'expired' | 'unavailable';
  code: string;
  schema_version?: number;
  saved_at?: string;
  expires_at?: string;
};


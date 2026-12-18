/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Schema verdict for one destination or expected database.
 */
export type ProjectPromotionPostgresSchemaRow = {
  database_id: string;
  status: 'match' | 'drift' | 'unknown';
  code: string;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The manual, automatic, and undo retention deadlines for a rollback target and its retained layer size.
 */
export type AppRollbackProtection = {
  deployment_id: string;
  manual_until: string;
  automatic_until?: string;
  undo_until?: string;
  layer_bytes: number;
};


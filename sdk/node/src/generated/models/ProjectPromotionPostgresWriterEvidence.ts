/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Selects one migration and the exact retained pull request commit pair.
 */
export type ProjectPromotionPostgresWriterEvidence = {
  schema_version: 1;
  app: string;
  pr: number;
  migration: string;
  base_sha: string;
  head_sha: string;
};


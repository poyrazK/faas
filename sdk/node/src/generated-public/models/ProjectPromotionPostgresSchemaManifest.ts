/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresSchemaBaseline } from './ProjectPromotionPostgresSchemaBaseline.js';
/**
 * Reviewed SHA-256 digests for the complete destination managed PostgreSQL inventory.
 */
export type ProjectPromotionPostgresSchemaManifest = {
  schema_version: 1;
  project_id: string;
  environment_id: string;
  databases: Array<ProjectPromotionPostgresSchemaBaseline>;
};


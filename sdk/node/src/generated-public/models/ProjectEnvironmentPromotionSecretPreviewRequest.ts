/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectPromotionPostgresSchemaManifest } from './ProjectPromotionPostgresSchemaManifest.js';
import type { ProjectPromotionPostgresWriterEvidence } from './ProjectPromotionPostgresWriterEvidence.js';
/**
 * Environment promotion preview inputs referencing staged immutable secrets without plaintext values.
 */
export type ProjectEnvironmentPromotionSecretPreviewRequest = {
  postgres_schema_baselines?: ProjectPromotionPostgresSchemaManifest;
  postgres_writer_evidence?: ProjectPromotionPostgresWriterEvidence;
  from_environment: string;
  sync_config: boolean;
  verify: boolean;
  /**
   * Complete destination secret key/version maps by workload. Values must be staged immutable UUIDs, never plaintext.
   */
  secrets: Record<string, Record<string, string>>;
};


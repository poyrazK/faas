/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationWriterCase } from './PostgresMigrationWriterCase.js';
import type { ProjectPromotionPostgresWriterEvidence } from './ProjectPromotionPostgresWriterEvidence.js';
import type { ProjectPromotionPostgresWriterRelease } from './ProjectPromotionPostgresWriterRelease.js';
/**
 * Read-only writer compatibility verdict for the selected source and destination releases.
 */
export type ProjectPromotionPostgresWriterGate = {
  /**
   * True when the preview token requires this writer rehearsal at admission and queued dispatch.
   */
  enforced_at_promotion?: boolean;
  evidence: ProjectPromotionPostgresWriterEvidence;
  status: string;
  code: string;
  next_step: string;
  source?: ProjectPromotionPostgresWriterRelease;
  destination?: ProjectPromotionPostgresWriterRelease;
  /**
   * Retained PR base commit when the rehearsal pair differs from the selected releases.
   */
  rehearsal_base_sha?: string;
  /**
   * Retained PR head commit when the rehearsal pair differs from the selected releases.
   */
  rehearsal_head_sha?: string;
  writer_run_id?: string;
  cases?: Array<PostgresMigrationWriterCase>;
};


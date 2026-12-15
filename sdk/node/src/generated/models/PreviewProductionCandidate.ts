/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEvidence } from './ReleaseEvidence.js';
/**
 * The immutable candidate selected for promotion after preview verification.
 */
export type PreviewProductionCandidate = {
  deployment_id: string;
  revision: number;
  phase: string;
  summary: string;
  url: string;
  release_evidence?: ReleaseEvidence;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEvidence } from './ReleaseEvidence.js';
export type PreviewProductionCandidate = {
  deployment_id: string;
  revision: number;
  phase: string;
  summary: string;
  url: string;
  release_evidence?: ReleaseEvidence;
};


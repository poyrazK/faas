/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdictEvidence } from './RouteReleaseVerdictEvidence.js';
/**
 * Immutable route release comparison evidence as saved for the candidate release.
 */
export type RouteReleaseVerdictSnapshot = {
  evidence_sha256: string;
  saved_at: string;
  evidence: RouteReleaseVerdictEvidence;
};


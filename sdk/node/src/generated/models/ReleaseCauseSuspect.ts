/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseCauseEvidence } from './ReleaseCauseEvidence.js';
/**
 * A pull request, or a commit that names none.
 */
export type ReleaseCauseSuspect = {
  commit_sha: string;
  pull_request?: number;
  title: string;
  author?: string;
  url: string;
  confidence: 'high' | 'medium' | 'low';
  evidence: Array<ReleaseCauseEvidence>;
};


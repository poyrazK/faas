/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffConfigEvidence } from './ReleaseDiffConfigEvidence.js';
import type { ReleaseDiffKey } from './ReleaseDiffKey.js';
/**
 * How the effective startup configuration differs by key, or how the retained app configuration revisions differ.
 */
export type ReleaseDiffConfig = {
  /**
   * False when the releases lack comparable configuration evidence.
   */
  known: boolean;
  note?: string;
  from_evidence?: ReleaseDiffConfigEvidence;
  to_evidence?: ReleaseDiffConfigEvidence;
  variables: Array<ReleaseDiffKey>;
  secrets: Array<ReleaseDiffKey>;
};


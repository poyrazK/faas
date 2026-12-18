/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SourceConfigurationCheck } from './SourceConfigurationCheck.js';
/**
 * Metadata-only configuration diagnosis for a single-app PR preview head.
 */
export type PreviewConfigurationReport = {
  commit_sha: string;
  scope: string;
  status: 'ready' | 'blocked' | 'unknown' | 'provisioning';
  checks: Array<SourceConfigurationCheck>;
};


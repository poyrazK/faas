/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SourceConfigurationCheck } from './SourceConfigurationCheck.js';
/**
 * Metadata-only configuration checks for the exact production source and app.
 */
export type SourceConfigurationPreflight = {
  app_id: string;
  app: string;
  scope: string;
  commit_sha: string;
  status: 'ready' | 'blocked' | 'unknown';
  checks: Array<SourceConfigurationCheck>;
};


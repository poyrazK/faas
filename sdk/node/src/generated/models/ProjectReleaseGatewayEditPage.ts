/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseGatewayEdit } from './ProjectReleaseGatewayEdit.js';
import type { ProjectReleaseGatewayEditBatch } from './ProjectReleaseGatewayEditBatch.js';
/**
 * Retained edits to app-owned gateway rules for authorized workloads in the selected environment at the time of the edit.
 */
export type ProjectReleaseGatewayEditPage = {
  coverage: 'complete' | 'partial' | 'unavailable';
  items: Array<ProjectReleaseGatewayEdit>;
  /**
   * Pass as gateway_before for the next page with the same selected activation pair.
   */
  next_before?: string;
  /**
   * The start of the expected retention window when the baseline is older. Earlier rows may have been pruned.
   */
  retention_cutoff?: string;
  /**
   * Redacted net changes for committed rule-set versions referenced by edits on this page.
   */
  policy_batches?: Array<ProjectReleaseGatewayEditBatch>;
};


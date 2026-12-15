/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Replay evidence from a bounded request to the selected preview workload.
 */
export type PreviewInspectionReplay = {
  /**
   * Production app at the preview root.
   */
  app: string;
  pr_number: number;
  deployment_id: string;
  method: 'GET' | 'HEAD';
  path: string;
  workload: string;
};


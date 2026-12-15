/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Identity and routing evidence for an event observed during a handler check.
 */
export type ReleaseEventHandlerEventEvidence = {
  source: string;
  type: string;
  /**
   * Accepted events of this source and type attributed to the fixture across attempts.
   */
  accepted_count: number;
  status: 'pending' | 'passed' | 'failed';
};


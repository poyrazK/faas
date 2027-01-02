/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One thing that broke, and how to see it again.
 */
export type PreviewTestProblem = {
  title: string;
  severity: 'high' | 'medium' | 'low';
  page?: string;
  steps: Array<string>;
  expected?: string;
  actual?: string;
  /**
   * The number of its screenshot; absent without one.
   */
  picture?: number;
};


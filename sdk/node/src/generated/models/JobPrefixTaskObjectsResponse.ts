/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { JobPrefixTaskObject } from './JobPrefixTaskObject.js';
/**
 * A prefix run task's objects, in key order, with where to reach them.
 */
export type JobPrefixTaskObjectsResponse = {
  run_id: string;
  task_index: number;
  bucket: string;
  prefix: string;
  output_prefix?: string;
  endpoint: string;
  region: string;
  objects: Array<JobPrefixTaskObject>;
};


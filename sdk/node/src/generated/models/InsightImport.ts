/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One import of event history into an environment.
 */
export type InsightImport = {
  id: string;
  name: string;
  status: 'running' | 'complete' | 'deleting';
  from: string;
  until: string;
  /**
   * The number of the batch the import expects next.
   */
  next_batch: number;
  accepted: number;
  dropped: number;
  created_at: string;
  completed_at?: string;
};


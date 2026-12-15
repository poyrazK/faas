/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Counts of running instances that match, differ from, or lack evidence for the selected keys.
 */
export type ProjectReleaseWorkloadConfigAdoptionCounts = {
  app_id: string;
  app_slug: string;
  keys: Array<string>;
  /**
   * Total distinct keys found in retained edits for the workload.
   */
  key_count: number;
  checked_key_count: number;
  running: number;
  /**
   * Instances with evidence matching every checked key.
   */
  matching: number;
  /**
   * Instances with evidence of at least one different checked key.
   */
  different: number;
  /**
   * Instances lacking sufficient comparable evidence.
   */
  unknown: number;
};


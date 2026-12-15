/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Whether an enabled workload produced evidence for the current rehearsal.
 */
export type PostgresMigrationTrafficMeasurement = {
  status: 'waiting_for_rehearsal' | 'measured' | 'not_measured' | 'unavailable';
  /**
   * Reason for the traffic measurement status.
   */
  code: string;
  next_action: string;
};


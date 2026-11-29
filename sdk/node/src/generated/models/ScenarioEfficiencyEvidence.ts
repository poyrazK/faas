/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEfficiencyMeasurements } from './ReleaseEfficiencyMeasurements.js';
/**
 * Settled compute and request measurements for one rehearsal window.
 */
export type ScenarioEfficiencyEvidence = {
  status: 'pending' | 'available' | 'traffic_unavailable' | 'mixed_workload';
  requests: number;
  successes: number;
  metrics?: ReleaseEfficiencyMeasurements;
};


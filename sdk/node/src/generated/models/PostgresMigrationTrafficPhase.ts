/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTrafficSample } from './PostgresMigrationTrafficSample.js';
/**
 * One read and one write sample, when available, from a rehearsal phase.
 */
export type PostgresMigrationTrafficPhase = {
  read?: PostgresMigrationTrafficSample;
  write?: PostgresMigrationTrafficSample;
};


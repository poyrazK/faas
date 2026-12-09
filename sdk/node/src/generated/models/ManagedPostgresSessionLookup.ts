/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresSession } from './ManagedPostgresSession.js';
/**
 * Result of an exact session inspection on the selected primary.
 */
export type ManagedPostgresSessionLookup = {
  pid: number;
  status: 'found' | 'gone' | 'pid_reused' | 'parked' | 'unavailable';
  sampled_at?: string;
  session?: ManagedPostgresSession;
};


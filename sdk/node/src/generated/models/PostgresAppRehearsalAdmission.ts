/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresAppRehearsalAppCapacity } from './PostgresAppRehearsalAppCapacity.js';
/**
 * Readiness verdict for starting a PostgreSQL recovery rehearsal with an isolated app.
 */
export type PostgresAppRehearsalAdmission = {
  status: 'requires_approval' | 'blocked' | 'unknown';
  code: string;
  detail: string;
  next_action: string;
  checked_at: string;
  app_capacity?: PostgresAppRehearsalAppCapacity;
};


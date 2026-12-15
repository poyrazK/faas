/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Session context from the same primary activity sample as the lock relationships.
 */
export type ManagedPostgresLockBlockerSession = {
  pid: number;
  /**
   * PostgreSQL session state.
   */
  state: string;
  /**
   * Age of the open transaction at sample time.
   */
  transaction_age_ms?: number;
  /**
   * Whether the blocker was also waiting on a lock.
   */
  waiting_on_lock: boolean;
  /**
   * Client-reported application name from the same activity sample.
   */
  application_name?: string;
  /**
   * PostgreSQL wait event type at sample time.
   */
  wait_event_type?: string;
  /**
   * PostgreSQL wait event at sample time.
   */
  wait_event?: string;
  /**
   * The blocker session's original backend start time.
   */
  backend_start?: string;
};


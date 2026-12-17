/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The reviewed routing audit ID and cutover options for reversing a checked rollback.
 */
export type AppRollbackUndoRequest = {
  /**
   * Server-side time limit in seconds from admission to routing for a checked code rollback. Omit to leave the cutover period unlimited.
   */
  cutover_within_seconds?: number;
  /**
   * Routing audit ID of the original checked rollback from the preview.
   */
  expected_audit_id: string;
  verify?: boolean;
  /**
   * Probe the prepared revision before moving traffic. Requires verify.
   */
  verify_before_cutover?: boolean;
};


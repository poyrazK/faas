/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Protection observed for the exact version when cleanup deferred a deletion.
 */
export type ObjectLifecycleProtectionDeferral = {
  reason: 'legal_hold' | 'event_hold' | 'retention';
  observed_at: string;
  /**
   * Observed retain-until deadline for fixed retention.
   */
  retain_until?: string;
};


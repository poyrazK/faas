/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One UTC calendar month of sandbox session running time (ADR-20261214155209 amendment 1).
 */
export type SandboxUsageSummaryResponse = {
  /**
   * The platform's sandbox billing mode now.
   */
  billing_mode: 'off' | 'shadow' | 'live';
  /**
   * Sessions with billed running time this month.
   */
  sessions: number;
  /**
   * Billed sandbox running time. Already part of used_gb_hours and draws on the same allowance.
   */
  gb_hours: number;
  /**
   * Running time measured while billing was in shadow mode: what would have been billed. Not billed and not part of used_gb_hours.
   */
  shadow_gb_hours: number;
};


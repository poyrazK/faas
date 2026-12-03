/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Digest returned by the exact settled comparison to save.
 */
export type SaveRouteReleaseVerdictRequest = {
  evidence_sha256: string;
  /**
   * Revalidate the evidence digest against current budgets and telemetry even if the verdict is already saved.
   */
  require_current?: boolean;
};


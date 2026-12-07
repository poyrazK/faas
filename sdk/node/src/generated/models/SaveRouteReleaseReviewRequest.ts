/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Digest returned by the settled budgeted route review to save.
 */
export type SaveRouteReleaseReviewRequest = {
  evidence_sha256: string;
  /**
   * Revalidate the evidence digest against current budgets and telemetry even if the review is already saved.
   */
  require_current?: boolean;
};


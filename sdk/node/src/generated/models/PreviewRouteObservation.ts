/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewRequestLookup } from './PreviewRequestLookup.js';
/**
 * An HTTP observation tied to one deployment and commit.
 */
export type PreviewRouteObservation = (PreviewRequestLookup & {
  commit_sha: string;
  http_status: number;
  observed_at: string;
  evidence_url: string;
});


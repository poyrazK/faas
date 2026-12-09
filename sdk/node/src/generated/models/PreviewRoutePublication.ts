/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The tracking result for a preview route comparison handed off to a release.
 */
export type PreviewRoutePublication = {
  status: 'queued' | 'published' | 'retry_available' | 'superseded';
  github_check_url?: string;
  published_at?: string;
};


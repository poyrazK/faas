/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigPublication } from './ProjectReleaseConfigPublication.js';
/**
 * Configuration versions recorded after the baseline through the target, in descending version order.
 */
export type ProjectReleaseConfigPublicationPage = {
  coverage: 'complete' | 'partial' | 'unavailable';
  items: Array<ProjectReleaseConfigPublication>;
  /**
   * Pass as config_before for the next page with the same selected activation pair.
   */
  next_before?: number;
};


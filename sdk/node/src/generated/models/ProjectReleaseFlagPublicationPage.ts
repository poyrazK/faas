/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseFlagPublication } from './ProjectReleaseFlagPublication.js';
/**
 * Recorded flag version publications within the selected interval, newest version first.
 */
export type ProjectReleaseFlagPublicationPage = {
  coverage: 'complete' | 'partial' | 'unavailable';
  items: Array<ProjectReleaseFlagPublication>;
  /**
   * Pass as flag_before for the next page of flag publications for the same activation pair.
   */
  next_before?: number;
};


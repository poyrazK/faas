/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { VisualCheckPage } from './VisualCheckPage.js';
/**
 * How a release's pages look next to the release before it.
 */
export type VisualCheck = {
  deployment_id: string;
  app: string;
  /**
   * first means there was nothing to compare with. failed means a page could not be compared.
   */
  state: 'pending' | 'first' | 'unchanged' | 'changed' | 'failed';
  /**
   * Why the check failed, or why it is tried again.
   */
  detail?: string;
  /**
   * The release it was compared with.
   */
  base_deployment_id?: string;
  width: number;
  max_difference_percent: number;
  pages: Array<VisualCheckPage>;
  /**
   * The release takes no more traffic until the check passes or someone accepts it.
   */
  holding: boolean;
  finished_at?: string;
  accepted_at?: string;
  accepted_by?: string;
  accept_comment?: string;
};


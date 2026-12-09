/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An authorized saved rebuild that can be selected against its original link.
 */
export type ReleaseRebuildChoice = {
  app: string;
  app_id: string;
  original_deployment_id: string;
  rebuild_id: string;
  deployment_id?: string;
  build_id?: string;
  build_status?: string;
  commit_sha: string;
  cache_mode: 'reuse' | 'bypass';
  status: string;
};


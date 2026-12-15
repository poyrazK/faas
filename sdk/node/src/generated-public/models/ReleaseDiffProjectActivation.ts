/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A committed switch of the default project release graph for the target workload.
 */
export type ReleaseDiffProjectActivation = {
  id: string;
  release_id: string;
  environment: string;
  previous_release_id?: string;
  previous_deployment_id?: string;
  previous_activation_id?: string;
};


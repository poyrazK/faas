/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Matching configured connection limits across the serving Data API replicas of one binding, including any reserved refresh reader.
 */
export type DataAPIPoolEvidence = {
  version: 1;
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  database_id: string;
  binding_id: string;
  deployment_id?: string;
  status: 'observed' | 'unknown';
  code: 'data_api_pool_observed' | 'data_api_pool_binding_unverified' | 'data_api_pool_serving_release_unverified' | 'data_api_pool_configuration_unverified' | 'data_api_pool_observations_incomplete' | 'data_api_pool_observations_conflict';
  source: 'data_api_runtime_report';
  pool_max?: number;
  observed_replicas?: number;
  observed_at?: string;
  expires_at?: string;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewRouteObservation } from './PreviewRouteObservation.js';
import type { PreviewRouteProduction } from './PreviewRouteProduction.js';
import type { PreviewRoutePublication } from './PreviewRoutePublication.js';
export type PreviewRouteComparison = {
  app_id: string;
  workload_app_id: string;
  before: PreviewRouteObservation;
  after: PreviewRouteObservation;
  /**
   * The selected release returned a 2xx response.
   */
  recovered: boolean;
  comparison_url: string;
  publication?: PreviewRoutePublication;
  production?: PreviewRouteProduction;
};


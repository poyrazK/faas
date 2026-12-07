/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PromotionServingVerification = {
  status: 'pending' | 'verified' | 'failed' | 'unavailable' | 'superseded';
  expected_deployment_id: string;
  observed_deployment_id?: string;
  url?: string;
  http_status?: number;
  checked_at: string;
  /**
   * Gateway request ID of the attributed production response when captured.
   */
  request_id?: string;
};


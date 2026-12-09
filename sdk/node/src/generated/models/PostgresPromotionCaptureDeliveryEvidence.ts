/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Latest retained successful delivery for this webhook selection and policy revision, when present.
 */
export type PostgresPromotionCaptureDeliveryEvidence = {
  status: 'confirmed' | 'no_retained_confirmation';
  promotion_id?: string;
  delivery_id?: string;
  delivered_at?: string;
};


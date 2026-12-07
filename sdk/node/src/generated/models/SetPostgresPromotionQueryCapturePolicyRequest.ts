/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SetPostgresPromotionQueryAlertRequest } from './SetPostgresPromotionQueryAlertRequest.js';
export type SetPostgresPromotionQueryCapturePolicyRequest = {
  /**
   * A ready binding UUID, or an empty string to disable future capture.
   */
  binding_id: string;
  /**
   * Omit to keep the current webhook for the same binding. A new binding clears the old selection.
   */
  regression_alert?: SetPostgresPromotionQueryAlertRequest;
};


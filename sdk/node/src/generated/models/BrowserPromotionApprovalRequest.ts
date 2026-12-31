/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exact reviewed environment promotion submitted for human browser authorization.
 */
export type BrowserPromotionApprovalRequest = {
  promotion_token: string;
  reason: string;
  /**
   * How long the review link works. Five minutes when omitted.
   */
  expires_in_seconds?: number;
};


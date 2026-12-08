/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Opt-in retained-event check at the production traffic write. The proposed subscription set comes from the target deployment.
 */
export type EventLossPromotionPolicy = {
  /**
   * Inclusive platform acceptance timestamp.
   */
  from: string;
  /**
   * Exclusive platform acceptance timestamp.
   */
  until: string;
  limit?: number;
  /**
   * Maximum examined events that may lose a subscription match.
   */
  max_event_loss: number;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An app webhook’s subscription to retained rollout outcomes.
 */
export type RolloutOutcomeSubscription = {
  app: string;
  app_id: string;
  webhook_id: string;
  event: 'rollout.outcome.recorded';
  status: 'subscribed' | 'already_subscribed';
};


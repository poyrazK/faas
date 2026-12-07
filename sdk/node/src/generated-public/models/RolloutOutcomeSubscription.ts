/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type RolloutOutcomeSubscription = {
  app: string;
  app_id: string;
  webhook_id: string;
  event: 'rollout.outcome.recorded';
  status: 'subscribed' | 'already_subscribed';
};


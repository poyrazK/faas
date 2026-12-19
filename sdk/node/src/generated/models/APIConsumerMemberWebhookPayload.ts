/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Data delivered with consumer.member_joined when an invited person joins a consumer's team, and with consumer.member_removed when a joined member is removed. Withdrawn invites send nothing.
 */
export type APIConsumerMemberWebhookPayload = {
  app_id: string;
  consumer_id: string;
  external_ref: string;
  member_id: string;
  email: string;
  role: 'owner' | 'admin' | 'member';
  occurred_at: string;
};


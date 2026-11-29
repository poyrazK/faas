/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppWebhookDataChangeRule } from './AppWebhookDataChangeRule.js';
/**
 * Data API row changes a webhook receives (ADR-20261129210000). A change is delivered when any rule matches; the delivery's payload is the change event (id, type, time, data).
 */
export type AppWebhookDataChange = {
  rules: Array<AppWebhookDataChangeRule>;
};


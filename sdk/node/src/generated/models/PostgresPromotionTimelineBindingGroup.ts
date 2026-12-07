/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineBindingWindow } from './PostgresPromotionTimelineBindingWindow.js';
export type PostgresPromotionTimelineBindingGroup = {
  binding_id?: string;
  kind: 'binding' | 'unattributed';
  app_id?: string;
  /**
   * App slug when the current binding resolves in the promotion destination.
   */
  app?: string;
  before?: PostgresPromotionTimelineBindingWindow;
  after?: PostgresPromotionTimelineBindingWindow;
};


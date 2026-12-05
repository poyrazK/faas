/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRoutingImpactChange } from './EventRoutingImpactChange.js';
/**
 * One retained event that gains or loses a matching subscription.
 */
export type EventRoutingImpactExample = {
  event_id: string;
  event_source: string;
  event_type: string;
  accepted_at: string;
  receipt_url: string;
  changes: Array<EventRoutingImpactChange>;
};


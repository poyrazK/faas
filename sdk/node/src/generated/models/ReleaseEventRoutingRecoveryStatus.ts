/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRecoveryStatusItem } from './ReleaseEventRoutingRecoveryStatusItem.js';
export type ReleaseEventRoutingRecoveryStatus = {
  incident_id: string;
  observed_at: string;
  items: Array<ReleaseEventRoutingRecoveryStatusItem>;
  next_cursor?: string;
};


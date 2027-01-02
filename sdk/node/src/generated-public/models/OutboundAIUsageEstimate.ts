/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Calls of one rollup estimated for the same reason.
 */
export type OutboundAIUsageEstimate = {
  /**
   * received_text: the answer was cut, and counts at the text that arrived. run_time: a Claude answer was cut while it hid output such as thinking, and counts at how long it ran. no_answer: the provider never answered, and the call counts at the most it could have used. reserved_maximum: the answer does not show what was used, and the call counts at the most it could have used.
   */
  reason: 'received_text' | 'run_time' | 'no_answer' | 'reserved_maximum';
  requests: number;
  cost_millicents: number;
};


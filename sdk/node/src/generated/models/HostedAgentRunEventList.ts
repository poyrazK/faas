/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { HostedAgentRunEvent } from './HostedAgentRunEvent.js';
/**
 * A page of a hosted run's timeline, oldest first.
 */
export type HostedAgentRunEventList = {
  items: Array<HostedAgentRunEvent>;
  /**
   * The `after` value of the next page.
   */
  next_after: number;
  /**
   * Events left out because the timeline was full.
   */
  dropped: number;
  /**
   * Events kept without their content because a content limit was reached.
   */
  content_dropped?: number;
  /**
   * The run has ended and this page reaches the end of its timeline.
   */
  finished: boolean;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One entry of a hosted run's timeline.
 */
export type HostedAgentRunEvent = {
  /**
   * The event's position, from 1 without gaps.
   */
  seq: number;
  type: 'state' | 'boot' | 'cancel_requested' | 'output' | 'tool_started' | 'tool_finished' | 'tool_refused' | 'approval_requested' | 'approval_closed' | 'tainted' | 'model_call' | 'loop_detected' | 'setup_started' | 'setup_finished';
  at: string;
  /**
   * Metadata of the event; its keys depend on the type.
   */
  data: Record<string, any>;
  /**
   * The event's recorded content can be read.
   */
  has_content?: boolean;
};


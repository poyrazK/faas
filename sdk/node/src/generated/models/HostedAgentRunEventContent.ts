/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What one event of a hosted run read and wrote, redacted. A missing side was not recorded.
 */
export type HostedAgentRunEventContent = {
  seq: number;
  /**
   * The event's type.
   */
  type: string;
  /**
   * A tool's arguments, or the messages a model call added.
   */
  input?: string;
  input_truncated?: boolean;
  /**
   * A tool's result, a model's answer, or the text the harness printed.
   */
  output?: string;
  output_truncated?: boolean;
  /**
   * When the content is deleted.
   */
  expires_at: string;
};


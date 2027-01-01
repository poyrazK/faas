/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewTesterLogin } from './PreviewTesterLogin.js';
/**
 * How an agent tests the previews of an app.
 */
export type SetPreviewTesterRequest = {
  /**
   * The account's own AI integration, which pays for the model.
   */
  integration_id: string;
  model: string;
  /**
   * What a customer does in the app. Without any, the agent explores what the pull request changed.
   */
  tasks?: Array<string>;
  /**
   * When previews are tested by themselves: never, once per pull request, or after every push.
   */
  automatic?: 'off' | 'pull_request' | 'push';
  max_steps?: number;
  logins?: Array<PreviewTesterLogin>;
};


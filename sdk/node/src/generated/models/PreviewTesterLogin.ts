/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A login the agent may type into the preview. The agent knows its name, never its value.
 */
export type PreviewTesterLogin = {
  name: string;
  /**
   * A value of a secret group.
   */
  secret: {
    group: string;
    key: string;
  };
  /**
   * The value is the seed of a one-time code; the current code is typed.
   */
  totp?: boolean;
};


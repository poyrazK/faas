/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Request to issue a scoped AI development credential.
 */
export type AIDevelopmentIssue = {
  name: string;
  integration_id?: string;
  /**
   * New OpenAI bearer for Free pilot setup only.
   */
  authorization?: string;
  environment: 'development' | 'production' | 'preview';
  approve_preview?: boolean;
  expires_in_hours: number;
  budget_millicents: number;
  models: Array<string>;
};


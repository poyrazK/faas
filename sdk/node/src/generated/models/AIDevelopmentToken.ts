/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Scoped AI development credential and its limits.
 */
export type AIDevelopmentToken = {
  id: string;
  app_id: string;
  name: string;
  integration_id: string;
  environment: 'development' | 'production' | 'preview';
  models: Array<string>;
  budget_millicents: number;
  pilot: boolean;
  expires_at: string;
  revoked_at?: string;
  used_millicents: number;
  calls: number;
};


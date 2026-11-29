/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type EnvExecResponse = {
  app: string;
  scope: string;
  /**
   * Every variable of the scope; sealed values win over plain ones.
   */
  variables: Record<string, string>;
  /**
   * The keys whose values were sealed, sorted.
   */
  sealed_keys: Array<string>;
};


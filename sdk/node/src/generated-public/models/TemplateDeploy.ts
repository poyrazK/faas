/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * How the console deploys a starter that needs no setup (ADR-20261206162856):
 * upload GET /v1/templates/{name}/archive, setting runtime and handler
 * for a function starter. Present only on such starters, and only while
 * the one_click_starters platform flag is on; absent, the starter keeps
 * the CLI step.
 *
 */
export type TemplateDeploy = {
  type: 'app' | 'function';
  /**
   * The function runtime, e.g. node22. Function starters only.
   */
  runtime?: string;
  /**
   * The function handler. Function starters only.
   */
  handler?: string;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxDesktopRun } from './SandboxDesktopRun.js';
/**
 * A page of one kind of model-driven run from every sandbox session, newest first. Runs omit answer, data and schema; read them at result_url. Pass next_before as before to read the next page.
 */
export type SandboxRunList = {
  runs: Array<SandboxDesktopRun>;
  next_before?: string;
};


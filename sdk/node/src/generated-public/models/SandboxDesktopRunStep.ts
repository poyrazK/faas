/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxDesktopRunAction } from './SandboxDesktopRunAction.js';
/**
 * One model turn of a run.
 */
export type SandboxDesktopRunStep = {
  'n': number;
  note?: string;
  actions: Array<SandboxDesktopRunAction>;
  ai_request_id?: string;
};


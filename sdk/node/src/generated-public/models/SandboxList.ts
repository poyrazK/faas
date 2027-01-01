/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Sandbox } from './Sandbox.js';
/**
 * A page of sandbox sessions, newest first. A page filtered by labels can be short and still have a next_before.
 */
export type SandboxList = {
  items: Array<Sandbox>;
  next_before?: string;
};


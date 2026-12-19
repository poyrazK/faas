/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseSwitch } from './DatabaseSwitch.js';
import type { PostgresRestoreSwitchCheck } from './PostgresRestoreSwitchCheck.js';
import type { PostgresRestoreSwitchVerification } from './PostgresRestoreSwitchVerification.js';
/**
 * Current switch state and its last recorded verification outcomes.
 */
export type PostgresRestoreSwitchStatus = {
  app: string;
  switch: DatabaseSwitch;
  latest_attempt?: PostgresRestoreSwitchVerification;
  last_pass?: PostgresRestoreSwitchVerification;
  check?: PostgresRestoreSwitchCheck;
};


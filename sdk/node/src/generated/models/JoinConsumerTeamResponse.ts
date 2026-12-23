/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerTeamMember } from './ConsumerTeamMember.js';
/**
 * The new member and, on key APIs, their first key, shown once.
 */
export type JoinConsumerTeamResponse = {
  member: ConsumerTeamMember;
  key?: string;
  key_id?: string;
  /**
   * True when the invitee joins by signing in with OAuth instead.
   */
  oauth?: boolean;
};


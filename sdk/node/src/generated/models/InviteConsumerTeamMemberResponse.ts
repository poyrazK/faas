/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerTeamMember } from './ConsumerTeamMember.js';
/**
 * The new invite and its join URL, shown only here.
 */
export type InviteConsumerTeamMemberResponse = {
  member: ConsumerTeamMember;
  join_url: string;
  /**
   * Whether Gregale emailed the invite.
   */
  emailed: boolean;
};


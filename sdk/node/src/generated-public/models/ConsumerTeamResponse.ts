/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerTeamMember } from './ConsumerTeamMember.js';
/**
 * A consumer team, its seats, and the caller's own member.
 */
export type ConsumerTeamResponse = {
  members: Array<ConsumerTeamMember>;
  /**
   * Seats the current plan allows.
   */
  seats: number;
  /**
   * Active members plus unexpired invites.
   */
  seats_used: number;
  /**
   * The caller's member ID.
   */
  you: string;
  your_role: 'owner' | 'admin' | 'member';
  /**
   * A one-hour signed link to the hosted team page; owner and admins only.
   */
  page_url?: string;
};


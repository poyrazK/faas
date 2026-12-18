/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Invites one address to the team.
 */
export type InviteConsumerTeamMemberRequest = {
  email: string;
  /**
   * Defaults to member.
   */
  role?: 'admin' | 'member';
};


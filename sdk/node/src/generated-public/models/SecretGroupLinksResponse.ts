/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretGroupLink } from './SecretGroupLink.js';
/**
 * One secret group's links.
 */
export type SecretGroupLinksResponse = {
  group: string;
  links: Array<SecretGroupLink>;
  /**
   * The SecretGroupLinkCountMax limit.
   */
  limit: number;
};


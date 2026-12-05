/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A signed link to a stored file, as a sign_file operation's body carries it. Anyone holding the link can download the file until expires_at.
 */
export type DataAPISignedLink = {
  url: string;
  expires_at: string;
};


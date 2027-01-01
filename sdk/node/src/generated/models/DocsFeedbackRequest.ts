/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One report about a customer docs page.
 */
export type DocsFeedbackRequest = {
  /**
   * Docs page slug, such as rollouts.
   */
  page: string;
  /**
   * The heading or its anchor, when one section is wrong.
   */
  section?: string;
  /**
   * What is wrong and what the page should say.
   */
  feedback: string;
};


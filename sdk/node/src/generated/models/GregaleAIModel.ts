/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An AI model Gregale supplies.
 */
export type GregaleAIModel = {
  name: string;
  kind: 'chat' | 'embeddings';
  /**
   * Price per million input tokens in millicents (USD 0.00001).
   */
  input_millicents_per_mtok: number;
  /**
   * Price per million cached input tokens.
   */
  cached_input_millicents_per_mtok: number;
  /**
   * Price per million output tokens.
   */
  output_millicents_per_mtok: number;
  context_tokens: number;
  max_output_tokens: number;
};


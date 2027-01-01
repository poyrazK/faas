/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A supplied model as operators configure it.
 */
export type AISuppliedModel = {
  name: string;
  supplier: string;
  /**
   * The name the supplier uses.
   */
  supplier_model: string;
  kind: 'chat' | 'embeddings';
  output_limit_field: 'max_tokens' | 'max_completion_tokens';
  /**
   * Customer price of a million input tokens in millicents (USD 0.00001).
   */
  input_millicents_per_mtok: number;
  /**
   * Customer price of a million cached input tokens in millicents.
   */
  cached_input_millicents_per_mtok: number;
  /**
   * Customer price of a million output tokens in millicents.
   */
  output_millicents_per_mtok: number;
  context_tokens: number;
  max_output_tokens: number;
  enabled: boolean;
  /**
   * Set by the server.
   */
  updated_at?: string;
};


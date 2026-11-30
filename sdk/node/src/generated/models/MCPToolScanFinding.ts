/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One rule match of a tool safety scan.
 */
export type MCPToolScanFinding = {
  /**
   * Such as instruction_override, concealment, sensitive_file or exfiltration.
   */
  rule: string;
  severity: 'high' | 'medium' | 'low';
  kind: 'tool' | 'prompt' | 'resource' | 'resource_template';
  name: string;
  /**
   * JSON pointer to the matched text within the item.
   */
  path: string;
  /**
   * The matched text, escaped and at most 120 characters.
   */
  excerpt?: string;
  /**
   * SHA-256 of the whole field; a review covers exactly this text.
   */
  text_sha256?: string;
};


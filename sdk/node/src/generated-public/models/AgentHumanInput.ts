/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AgentHumanAnswer } from './AgentHumanAnswer.js';
/**
 * A question from a hosted agent, its deadline and state, and the reply if answered.
 */
export type AgentHumanInput = {
  input_id: string;
  app: string;
  thread_id: string;
  state: 'pending' | 'answered' | 'cancelled' | 'expired';
  created_at: string;
  expires_at: string;
  closed_at?: string;
  question: string;
  untrusted: boolean;
  answer?: AgentHumanAnswer;
  choices?: Array<string>;
  fields?: Array<{
    name: string;
    label: string;
    type: 'text' | 'choice';
    required?: boolean;
    choices?: Array<string>;
  }>;
};


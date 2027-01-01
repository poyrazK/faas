/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxBrowserRunRecipe } from './SandboxBrowserRunRecipe.js';
import type { SandboxDesktopRunError } from './SandboxDesktopRunError.js';
import type { SandboxDesktopRunFile } from './SandboxDesktopRunFile.js';
import type { SandboxDesktopRunHelp } from './SandboxDesktopRunHelp.js';
import type { SandboxDesktopRunStep } from './SandboxDesktopRunStep.js';
import type { SandboxDesktopRunUsage } from './SandboxDesktopRunUsage.js';
/**
 * A model's work on a goal in a sandbox session.
 */
export type SandboxDesktopRun = {
  id: string;
  sandbox_id: string;
  state: 'queued' | 'thinking' | 'acting' | 'waiting_for_person' | 'succeeded' | 'failed' | 'cancelled';
  goal: string;
  integration_id: string;
  model: string;
  view?: string;
  confirm?: string;
  start_url?: string;
  schema?: any;
  max_steps: number;
  steps: number;
  answer?: string;
  data?: any;
  error?: SandboxDesktopRunError;
  help?: SandboxDesktopRunHelp;
  usage: SandboxDesktopRunUsage;
  created_at: string;
  finished_at?: string;
  result_url: string;
  existing?: boolean;
  trace?: Array<SandboxDesktopRunStep>;
  files?: Array<SandboxDesktopRunFile>;
  files_left_out?: number;
  files_error?: string;
  files_expire_at?: string;
  recipe?: SandboxBrowserRunRecipe;
  /**
   * Whether the model said the run reached its goal.
   */
  goal_reached?: boolean;
  /**
   * What kept the run from its goal.
   */
  goal_problem?: string;
};


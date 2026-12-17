/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BindingCheckFinding } from './BindingCheckFinding.js';
/**
 * The deployment pair, artifact size, deadline, and blockers for an undo of a committed rollback.
 */
export type AppRollbackUndoPreview = {
  operation_id: string;
  app_id: string;
  audit_id?: string;
  current_deployment_id: string;
  target_deployment_id: string;
  current_revision?: number;
  target_revision?: number;
  undo_until?: string;
  undo_operation_id?: string;
  layer_bytes?: number;
  ready: boolean;
  blocker_code?: string;
  blocker?: string;
  warnings?: Array<BindingCheckFinding>;
};


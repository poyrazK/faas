/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIModelAllowances } from './AIModelAllowances.js';
import type { AIModelSupplier } from './AIModelSupplier.js';
import type { AISuppliedModel } from './AISuppliedModel.js';
/**
 * Suppliers, models and allowances.
 */
export type AIModelCatalog = {
  suppliers: Array<AIModelSupplier>;
  models: Array<AISuppliedModel>;
  allowances: AIModelAllowances;
};


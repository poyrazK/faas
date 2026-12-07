/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DataAPIEmbeddingTableReport } from './DataAPIEmbeddingTableReport.js';
/**
 * A runtime's embedding progress report, read from its embedding queue.
 */
export type DataAPIEmbeddingReport = {
  version: 1;
  tables: Array<DataAPIEmbeddingTableReport>;
  last_embedded_at?: string;
};


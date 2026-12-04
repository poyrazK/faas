/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DataAPIEmbeddingTableReport } from './DataAPIEmbeddingTableReport.js';
/**
 * The embedding progress the app's runtime last reported.
 */
export type DataAPIEmbeddingStatus = {
  /**
   * When the platform received the embedding report.
   */
  reported_at: string;
  tables: Array<DataAPIEmbeddingTableReport>;
  /**
   * When the runtime last stored an embedding.
   */
  last_embedded_at?: string;
};


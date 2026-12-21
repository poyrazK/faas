/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryIncidentArguments } from './PostgresPromotionQueryIncidentArguments.js';
/**
 * A read-only tool call to review retained PostgreSQL query regression evidence.
 */
export type PostgresPromotionQueryIncidentCall = {
  tool: 'gregale_get_postgres_incident';
  arguments: PostgresPromotionQueryIncidentArguments;
};


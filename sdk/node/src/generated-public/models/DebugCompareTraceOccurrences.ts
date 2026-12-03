/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A count of matching traces and an example request identifier when available.
 */
export type DebugCompareTraceOccurrences = {
  /**
   * Usable traces with this kind on the recorded critical path. A trace may match more than one kind.
   */
  traces: number;
  /**
   * One inspected request for opening the request evidence.
   */
  example_request_id?: string;
};


/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Present when the app's guest memory peak over the last 7 days, measured for at least a day at its current size, fits a smaller ram_mb with room for twice that peak. Advice only. Shown where Gregale has released memory warnings to the account.
 */
export type DebugStatusMemorySize = {
  /**
   * The app's ram_mb today, which the suggestion would lower.
   */
  current_mb: number;
  /**
   * The smaller ram_mb, in 64 MB steps; never below 256 MB.
   */
  suggested_mb: number;
  /**
   * The highest app memory measured in the window.
   */
  peak_mb: number;
  /**
   * How much of the 7-day window was measured at the current size.
   */
  window_hours: number;
  /**
   * How much less a running second bills at suggested_mb (billing charges ram_mb + 8 MB).
   */
  saving_percent: number;
  /**
   * The same suggestion the app health memory_size check gives.
   */
  advice: string;
};


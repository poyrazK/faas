// The watch tools are read-only. Retry temporary MCP tool errors without
// treating their payload as a release snapshot.
function releaseWatchRetryDelay(result) {
  if (result?.isError !== true) return null;
  let problem = result.structuredContent ?? result.content?.[0]?.text;
  if (typeof problem === "string") {
    try { problem = JSON.parse(problem); } catch { return null; }
  }
  const rateLimited = problem?.status === 429 &&
    ["api_rate_limited", "rate_limited", "http_error"].includes(problem.code);
  if (problem?.code !== "timeout" && ![502, 503, 504].includes(problem?.status) && !rateLimited) return null;
  const seconds = problem.retry_after_seconds;
  return Number.isSafeInteger(seconds) && seconds > 0 ?
    Math.max(4000, Math.min(seconds * 1000, 2147483647)) : 4000;
}

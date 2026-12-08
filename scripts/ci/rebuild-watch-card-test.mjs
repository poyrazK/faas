import assert from "node:assert/strict";
import fs from "node:fs";
import { setImmediate } from "node:timers/promises";
import { runInNewContext } from "node:vm";

const resource = name => fs.readFileSync(new URL("../../pkg/mcpmanagement/" + name, import.meta.url), "utf8");
const script = resource("rebuild_watch.html").split("<script>")[1].split("</script>")[0]
  .replace("/* GREGALE_REBUILD_PROMOTION */", resource("rebuild_promotion.js"));
const elements = new Map();
function node(id) {
  if (!elements.has(id)) {
    const handlers = {};
    elements.set(id, {handlers, value: "", addEventListener: (event, fn) => { handlers[event] = fn; },
      replaceChildren() {}, removeAttribute() {}, querySelectorAll: () => [], querySelector: selector => node(id + selector)});
  }
  return elements.get(id);
}
const messages = [];
const host = {postMessage: message => messages.push(message)};
let onMessage;
const window = {parent: host, addEventListener: (_kind, listener) => { onMessage = listener; }};
function receive(message) {
  onMessage({source: host, origin: "https://host.example", data: {jsonrpc: "2.0", ...message}});
}
function toolResult(structuredContent) {
  receive({method: "ui/notifications/tool-result", params: {structuredContent}});
}

async function attachCard() {
  elements.clear();
  messages.length = 0;
  runInNewContext(script, {
    window, document: {getElementById: node, addEventListener() {}}, URL,
    setTimeout: () => 1, clearTimeout() {},
  });
  const init = messages.find(message => message.method === "ui/initialize");
  receive({id: init.id, result: {protocolVersion: init.params.protocolVersion, hostCapabilities: {serverTools: true}}});
  await setImmediate();
}

await attachCard();

const head = "b".repeat(40);
const built = "a".repeat(40);
const deployment = "11111111-1111-4111-8111-111111111111";
const build = "22222222-2222-4222-8222-222222222222";
const selector = {repo: "octo/shop", commit_sha: head, app: "api", deployment_id: deployment};
const url = "https://gregale.dev/dashboard/apps/pr-42-api/deployments/" + deployment;
const action = args => ({tool: "gregale_open_release", arguments: args});
const headURL = url + "?preview_head=" + head + "#preview-response";
const result = {status: "preview_release", repo: selector.repo, commit_sha: head, source_url: headURL,
  next: action(selector), preview: {parent_app: "api", parent_app_id: "33333333-3333-4333-8333-333333333333",
    preview_app: "pr-42-api", preview_app_id: "44444444-4444-4444-8444-444444444444", pr_number: 42,
    deployment_id: deployment, commit_sha: built, pr_head_sha: head, status: "live", readiness: "pending"}};

toolResult(result);
assert.equal(node("commit").textContent, head);
assert.equal(node("release").href, headURL);
const refresh = node("refresh").handlers.click();
const call = messages.at(-1);
assert.equal(call.method, "tools/call");
assert.deepEqual({...call.params.arguments}, selector);

const nextPage = after_seq => action({...selector, build_id: build, after_seq});
const verified = {...result, build_logs_next: nextPage("0"),
  preview: {...result.preview, build_id: build, readiness: "ready",
    verification: {deployment_id: deployment, commit_sha: head, root_slug: "pr-42-api", http_status: 200}}};
receive({id: call.id, result: {structuredContent: verified}});
await refresh;
assert.match(node("http").textContent, /HTTP 200/);
assert.equal(node("release").href, verified.source_url);

const logRead = node("refresh").handlers.click();
const logCall = messages.at(-1);
assert.deepEqual({...logCall.params.arguments}, nextPage("0").arguments);
const log = {build_id: build, after_seq: "0", next_after_seq: "1", status: "available", more: false,
  lines: [{seq: "1", line: "Exact build output"}]};
receive({id: logCall.id, result: {structuredContent: {...verified, build_logs_next: nextPage("1"),
  preview: {...verified.preview, build_log_page: log}}}});
await logRead;
assert.equal(node("preview-log-lines").textContent, "Exact build output");

const unavailableRead = node("refresh").handlers.click();
const unavailableCall = messages.at(-1);
assert.deepEqual({...unavailableCall.params.arguments}, nextPage("1").arguments);
const unavailable = {...verified, build_logs_next: undefined, preview: {...verified.preview, build_id: undefined,
  build_log_page: {...log, after_seq: "1", status: "unavailable", lines: []}}};
receive({id: unavailableCall.id, result: {structuredContent: unavailable}});
await unavailableRead;
assert.match(node("preview-log-status").textContent, /unavailable/);
toolResult(verified);
const recoveredRead = node("refresh").handlers.click();
const recoveredCall = messages.at(-1);
assert.deepEqual({...recoveredCall.params.arguments}, nextPage("1").arguments);
receive({id: recoveredCall.id, result: {structuredContent: {...verified, build_logs_next: nextPage("2"),
  preview: {...verified.preview, build_log_page: {...log, after_seq: "1", next_after_seq: "2",
    lines: [{seq: "2", line: "Recovered output"}]}}}}});
await recoveredRead;
assert.equal(node("preview-log-lines").textContent, "Exact build output\nRecovered output");
assert.equal(node("preview-log-status").hidden, true);

toolResult({...verified, source_url: url + "?preview_head=" + built + "#preview-response"});
assert.match(node("message").textContent, /Could not confirm the exact preview/);
assert.equal(node("release").href, verified.source_url);
const inspect = {tool: "gregale_inspect_preview", arguments: {url: verified.source_url}};
toolResult({...verified, inspect_preview: inspect, preview: {...verified.preview, readiness: "superseded"}});
assert.equal(node("phase").textContent, "Superseded");
assert.equal(node("preview-route").hidden, true);
assert.equal(node("release").href, headURL);
toolResult({...verified, inspect_preview: inspect, verify_route_tool: "gregale_verify_preview_route"});
node("preview-route-path").value = "/items/5";
node("preview-route-method").value = "GET";
const pendingRoute = node("preview-route-run").handlers.click();
const request = messages.at(-1);
assert.equal(request.params.arguments.url, verified.source_url);
const response = {deployment_id: deployment, commit_sha: built, method: "GET", path: "/items/5", http_status: 503, body: "Fixture failure"};
receive({id: request.id, result: {structuredContent: {...response, pr_head_sha: "c".repeat(40)}}});
await pendingRoute;
assert.equal(node("preview-route-body").textContent, "");
assert.match(node("preview-route-status").textContent, /Could not confirm/);

node("preview-route-trace").checked = true;
const traceRoute = node("preview-route-run").handlers.click();
const traceCall = messages.at(-1);
const requestId = "a".repeat(32);
const lookup = {app: "api", workload_app: "api", deployment_id: deployment, request_id: requestId};
const evidenceURL = "https://gregale.dev/dashboard/apps/api/preview-requests/" + requestId +
  "?deployment_id=" + deployment + "&workload_app=api";
receive({id: traceCall.id, result: {structuredContent: {...response, pr_head_sha: head, workload_app: "api",
  recheck: {app: "api"}, trace: {status: "captured", request_id: requestId, evidence_url: evidenceURL, lookup}}}});
await traceRoute;
assert.equal(node("preview-route-body").textContent, "Fixture failure");
assert.equal(node("preview-route-comparison").hidden, false);

const later = "55555555-5555-4555-8555-555555555555";
const target = url.replace(deployment, later) + "?preview_head=" + "d".repeat(40) + "#preview-response";
node("preview-route-comparison-target").value = target.replace("#", "&extra=1#");
const before = messages.length;
await node("preview-route-comparison-run").handlers.click();
assert.equal(messages.length, before);
node("preview-route-comparison-target").value = target;
const compare = node("preview-route-comparison-run").handlers.click();
const compareCall = messages.at(-1);
assert.equal(compareCall.params.name, "gregale_verify_preview_route");
assert.equal(compareCall.params.arguments.target_url, target);
receive({id: compareCall.id, result: {isError: true, structuredContent: {message: "Fixture stopped after checking the target"}}});
await compare;

await attachCard();
toolResult(unavailable);
assert.match(node("preview-log-status").textContent, /unavailable/);
const freshRead = node("refresh").handlers.click();
const freshCall = messages.at(-1);
assert.deepEqual({...freshCall.params.arguments}, selector);
receive({id: freshCall.id, result: {structuredContent: verified}});
await freshRead;

const freshLogRead = node("refresh").handlers.click();
const freshLogCall = messages.at(-1);
assert.deepEqual({...freshLogCall.params.arguments}, nextPage("1").arguments);
receive({id: freshLogCall.id, result: {structuredContent: {...verified, build_logs_next: nextPage("2"),
  preview: {...verified.preview, build_log_page: {...log, after_seq: "1", next_after_seq: "2",
    lines: [{seq: "2", line: "Output from the restored cursor"}]}}}}});
await freshLogRead;
assert.equal(node("preview-log-lines").textContent, "Output from the restored cursor");

console.log("Release card preserved the PR head, receipt, refresh, log cursor, and route targets.");

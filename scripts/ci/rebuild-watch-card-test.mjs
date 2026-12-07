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
runInNewContext(script, {
  window, document: {getElementById: node, addEventListener() {}}, URL,
  setTimeout: () => 1, clearTimeout() {},
});
function receive(message) {
  onMessage({source: host, origin: "https://host.example", data: {jsonrpc: "2.0", ...message}});
}
function toolResult(structuredContent) {
  receive({method: "ui/notifications/tool-result", params: {structuredContent}});
}

const init = messages.find(message => message.method === "ui/initialize");
receive({id: init.id, result: {protocolVersion: init.params.protocolVersion, hostCapabilities: {serverTools: true}}});
await setImmediate();

const head = "b".repeat(40);
const built = "a".repeat(40);
const deployment = "11111111-1111-4111-8111-111111111111";
const build = "22222222-2222-4222-8222-222222222222";
const selector = {repo: "octo/shop", commit_sha: head, app: "api", deployment_id: deployment};
const url = "https://gregale.dev/dashboard/apps/pr-42-api/deployments/" + deployment;
const action = args => ({tool: "gregale_open_release", arguments: args});
const result = {status: "preview_release", repo: selector.repo, commit_sha: head, source_url: url + "#preview-response",
  next: action(selector), preview: {parent_app: "api", parent_app_id: "33333333-3333-4333-8333-333333333333",
    preview_app: "pr-42-api", preview_app_id: "44444444-4444-4444-8444-444444444444", pr_number: 42,
    deployment_id: deployment, commit_sha: built, pr_head_sha: head, status: "live", readiness: "pending"}};

toolResult(result);
assert.equal(node("commit").textContent, head);
const refresh = node("refresh").handlers.click();
const call = messages.at(-1);
assert.equal(call.method, "tools/call");
assert.deepEqual({...call.params.arguments}, selector);

const nextPage = after_seq => action({...selector, build_id: build, after_seq});
const verified = {...result, source_url: url + "?preview_head=" + head + "#preview-response", build_logs_next: nextPage("0"),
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

toolResult({...verified, source_url: url + "?preview_head=" + built + "#preview-response"});
assert.match(node("message").textContent, /Could not confirm the exact preview/);
assert.equal(node("release").href, verified.source_url);
console.log("Release card preserved the PR head, receipt, refresh and log cursor.");

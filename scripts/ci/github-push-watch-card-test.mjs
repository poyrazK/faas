import assert from "node:assert/strict";
import fs from "node:fs";
import { setImmediate } from "node:timers/promises";
import { runInNewContext } from "node:vm";

const resource = name => fs.readFileSync(new URL("../../pkg/mcpmanagement/" + name, import.meta.url), "utf8");
const script = resource("github_push_watch.html").split("<script>")[1].split("</script>")[0]
  .replace("/* GREGALE_REBUILD_PROMOTION */", resource("rebuild_promotion.js"));

function element() {
  const selectors = new Map();
  return {
    handlers: {}, dataset: {}, children: [], hidden: true,
    addEventListener(event, fn) { this.handlers[event] = fn; },
    append(...children) { this.children.push(...children); },
    replaceChildren(...children) { this.children = children; },
    removeAttribute() {},
    querySelectorAll: () => [],
    querySelector(selector) {
      if (!selectors.has(selector)) selectors.set(selector, element());
      return selectors.get(selector);
    },
    focus() {},
    select() {},
  };
}

async function attachCard(serverTools) {
  const elements = new Map();
  function node(id) {
    if (!elements.has(id)) elements.set(id, element());
    return elements.get(id);
  }
  const messages = [];
  const host = {postMessage: message => messages.push(message)};
  let onMessage;
  const window = {parent: host, addEventListener: (_kind, listener) => { onMessage = listener; }};
  function receive(message) {
    onMessage({source: host, origin: "https://host.example", data: {jsonrpc: "2.0", ...message}});
  }
  const document = {getElementById: node, createElement: element, addEventListener() {},
    querySelector: selector => selector === "main" ? node("main") : {content: "gregale.dev"}};
  runInNewContext(script, {window, document, setTimeout: () => 1, clearTimeout() {}});
  const init = messages.find(message => message.method === "ui/initialize");
  receive({id: init.id, result: {protocolVersion: init.params.protocolVersion, hostCapabilities: {serverTools}}});
  await setImmediate();
  return {
    node, messages, receive,
    result: structuredContent => receive({method: "ui/notifications/tool-result", params: {structuredContent}}),
    choices: () => node("deployment-choices").children.map(item => item.children[0]),
  };
}

const first = "11111111-1111-4111-8111-111111111111";
const second = "22222222-2222-4222-8222-222222222222";
const source = {app: "api", commit_sha: "a".repeat(40), branch: "main"};
const ci = {id: "51", attempt: "2", status: "completed", conclusion: "success"};
const ambiguous = {...source, app_id: "33333333-3333-4333-8333-333333333333", repository: "octo/shop", ci_run: ci,
  status: "ambiguous", terminal: true, deployment_ids: [first, second, first, "invalid"], message: "Select an exact deployment."};
const exact = {...ambiguous, deployment_id: second, deployment_ids: [], status: "verified", deployment_status: "live",
  actions_run: {id: "73", attempt: "3", status: "submitted"},
  http_check: {deployment_id: second, path: "/health", http_status: 200}};
const selection = {...source, run_id: ci.id, run_attempt: ci.attempt, deployment_id: second};

const watched = await attachCard(true);
watched.result(ambiguous);
assert.equal(watched.node("deployment-choices-row").hidden, false);
assert.equal(watched.node("refresh").hidden, true);
assert.deepEqual(watched.choices().map(button => button.textContent), [first, second]);
const click = watched.choices()[1].handlers.click();
const call = watched.messages.at(-1);
assert.equal(call.params.name, "gregale_get_github_push_release");
assert.deepEqual({...call.params.arguments}, selection);
watched.result({...exact, deployment_id: first});
assert.equal(watched.node("phase").textContent, "Select a deployment");
watched.receive({id: call.id, result: {structuredContent: {...exact, deployment_id: first}}});
await click;
assert.equal(watched.node("open-release").hidden, true);
assert.equal(watched.node("refresh").hidden, false);
assert.match(watched.node("notice").textContent, /Could not confirm the selected release/);

const retry = watched.node("refresh").handlers.click();
const retryCall = watched.messages.at(-1);
assert.deepEqual({...retryCall.params.arguments}, selection);
watched.receive({id: retryCall.id, result: {structuredContent: exact}});
await retry;
assert.equal(watched.node("deployment-choices-row").hidden, true);
assert.equal(watched.node("open-release").href, "https://gregale.dev/dashboard/releases/" + second);
assert.equal(watched.node("http").textContent, "GET /health · HTTP 200");

const resume = watched.node("refresh").handlers.click();
const resumeCall = watched.messages.at(-1);
assert.deepEqual({...resumeCall.params.arguments}, {...selection, deploy_run_id: "73", deploy_run_attempt: "3"});
watched.receive({id: resumeCall.id, result: {structuredContent: exact}});
await resume;

const manual = await attachCard(false);
manual.result(ambiguous);
manual.choices()[0].handlers.click();
assert.equal(manual.node("command").hidden, false);
assert.match(manual.node("command").value, new RegExp("--deployment '" + first + "'"));
assert.match(manual.node("command").value, /--run-id '51' --run-attempt '2'/);
assert(!manual.messages.some(message => message.method === "tools/call"));

const downstream = await attachCard(true);
const waiting = {...ambiguous, status: "actions_unavailable", terminal: false, deployment_ids: [],
  message: "Could not read .github/workflows/gregale.yml on GitHub."};
downstream.result(waiting);
assert.equal(downstream.node("phase").textContent, "Deploy workflow unavailable");
assert.equal(downstream.node("notice").textContent, waiting.message);
const refreshDownstream = downstream.node("refresh").handlers.click();
const downstreamCall = downstream.messages.at(-1);
assert.deepEqual({...downstreamCall.params.arguments}, {...source, run_id: ci.id, run_attempt: ci.attempt});
downstream.receive({id: downstreamCall.id, result: {structuredContent: {...waiting, status: "actions_running",
  message: "The GitHub Actions attempt is running.", actions_run: {id: "73", attempt: "3", status: "running"}}}});
await refreshDownstream;
assert.equal(downstream.node("phase").textContent, "Deploy running");
console.log("Production release card offered exact deployment choices and preserved the selected run when resuming.");

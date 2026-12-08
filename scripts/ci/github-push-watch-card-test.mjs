import assert from "node:assert/strict";
import fs from "node:fs";
import { setImmediate } from "node:timers/promises";
import { runInNewContext } from "node:vm";

const resource = name => fs.readFileSync(new URL("../../pkg/mcpmanagement/" + name, import.meta.url), "utf8");
const script = resource("github_push_watch.html").split("<script>")[1].split("</script>")[0]
  .replace("/* GREGALE_REBUILD_PROMOTION */", resource("rebuild_promotion.js"))
  .replace("/* GREGALE_RELEASE_WATCH_RETRY */", resource("release_watch_retry.js"));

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
  let nextTimer = 0;
  const timers = new Map();
  runInNewContext(script, {window, document,
    setTimeout(callback, delay) { const id = ++nextTimer; timers.set(id, {callback, delay}); return id; },
    clearTimeout(id) { timers.delete(id); },
  });
  function runTimer(delay) {
    const entry = [...timers].find(([, timer]) => timer.delay === delay);
    assert(entry, "Expected a " + delay + "ms timer");
    timers.delete(entry[0]);
    return entry[1].callback();
  }
  const init = messages.find(message => message.method === "ui/initialize");
  receive({id: init.id, result: {protocolVersion: init.params.protocolVersion, hostCapabilities: {serverTools}}});
  await setImmediate();
  return {
    node, messages, receive, runTimer,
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

const timeout = await attachCard(true);
const checking = {...exact, status: "checking", terminal: false, http_check: undefined};
const checkingArgs = {...selection, deploy_run_id: "73", deploy_run_attempt: "3"};
timeout.result(checking);
const timedOutRefresh = timeout.runTimer(4000);
assert.deepEqual({...timeout.messages.at(-1).params.arguments}, checkingArgs);
timeout.runTimer(35000);
await timedOutRefresh;
assert.equal(timeout.node("phase").textContent, "Checking readiness");
assert.equal(timeout.node("open-release").hidden, false);
assert.equal(timeout.node("copy").hidden, false);
assert.match(timeout.node("notice").textContent, /Retrying the selected release/);
const resumedRefresh = timeout.runTimer(4000);
const resumedCall = timeout.messages.at(-1);
assert.deepEqual({...resumedCall.params.arguments}, checkingArgs);
timeout.receive({id: resumedCall.id, result: {structuredContent: exact}});
await resumedRefresh;
assert.equal(timeout.node("phase").textContent, "Release verified");
assert.equal(timeout.node("notice").hidden, true);

const busy = await attachCard(true);
busy.result(checking);
const unavailableRefresh = busy.runTimer(4000);
const unavailableCall = busy.messages.at(-1);
assert.deepEqual({...unavailableCall.params.arguments}, checkingArgs);
const unavailableRead = {isError: true, structuredContent: {status: 503, code: "capacity_unavailable"}};
busy.receive({method: "ui/notifications/tool-result", params: unavailableRead});
busy.receive({id: unavailableCall.id, result: unavailableRead});
await unavailableRefresh;
assert.equal(busy.node("phase").textContent, "Checking readiness");
assert.equal(busy.node("open-release").hidden, false);
assert.match(busy.node("notice").textContent, /Retrying the selected release/);
const rateLimitedRefresh = busy.runTimer(4000);
const rateLimitedCall = busy.messages.at(-1);
assert.deepEqual({...rateLimitedCall.params.arguments}, checkingArgs);
busy.receive({id: rateLimitedCall.id, result: {isError: true, content: [{type: "text",
  text: JSON.stringify({status: 429, code: "api_rate_limited", retry_after_seconds: 7})}]}});
await rateLimitedRefresh;
assert.throws(() => busy.runTimer(4000), /Expected a 4000ms timer/);
const capacityRecovered = busy.runTimer(7000);
const capacityRecoveredCall = busy.messages.at(-1);
assert.deepEqual({...capacityRecoveredCall.params.arguments}, checkingArgs);
busy.receive({id: capacityRecoveredCall.id, result: {structuredContent: exact}});
await capacityRecovered;
assert.equal(busy.node("phase").textContent, "Release verified");
assert.equal(busy.node("notice").hidden, true);

const choiceTimeout = await attachCard(true);
choiceTimeout.result(ambiguous);
const timedOutChoice = choiceTimeout.choices()[1].handlers.click();
choiceTimeout.runTimer(35000);
await timedOutChoice;
choiceTimeout.result(ambiguous);
const resumedChoice = choiceTimeout.runTimer(4000);
const resumedChoiceCall = choiceTimeout.messages.at(-1);
assert.deepEqual({...resumedChoiceCall.params.arguments}, selection);
choiceTimeout.receive({id: resumedChoiceCall.id, result: {structuredContent: exact}});
await resumedChoice;
assert.equal(choiceTimeout.node("open-release").href, "https://gregale.dev/dashboard/releases/" + second);

console.log("Production release card preserved the selected run during timeouts and retryable API errors.");

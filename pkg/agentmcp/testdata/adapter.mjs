import assert from "node:assert/strict";
import {readFileSync} from "node:fs";

const {default: run} = await import("data:text/javascript;base64," + readFileSync(0).toString("base64"));
const search = {name: "search", description: "Lookup", inputSchema: {type: "object"}, annotations: {readOnlyHint: true}};
const denied = {...search, name: "issue", annotations: {readOnlyHint: false}};
const discover = {supportedVersions: ["2026-07-28"], capabilities: {tools: {}}};
const result = {content: [{type: "text", text: "found", _meta: {secret: true}}], structuredContent: {count: 1}};
const list = {operation:"list"};
const call = {operation:"call", name:"search", arguments: {q:"Gregale"}};
const catalog = {tools: [search, denied, {...search, name:"private"}]};

async function check(input, replies, expected, methods) {
  const calls = [];
  const output = await run(input, {outbound: {async request(integration, request) {
    calls.push({integration, request});
    const reply = replies.shift();
    if (reply === null) throw new Error("private transport details");
    return {status:200, headers:{"content-type":"application/json; charset=utf-8"},
      body: JSON.stringify({jsonrpc:"2.0", id:calls.length, result:reply, ...reply?.override})};
  }}});
  assert.deepEqual(calls.map(c => c.request.body.method), methods);
  for (const {integration, request} of calls) {
    assert.equal(integration, "22222222-2222-4222-8222-222222222222");
    assert.equal(request.path, "/v1/mcp");
    assert.equal(request.method, "POST");
    assert.equal(request.body.params._meta["io.modelcontextprotocol/protocolVersion"], "2026-07-28");
    assert.equal(request.headers, undefined);
  }
  assert.deepEqual(output, expected);
  return calls;
}

const read = ["server/discover","tools/list"];
const invoke = [...read,"tools/call"];
const failed = code => ({status:"failed",code});
await check(list, [discover,catalog], {status:"listed",tools:[{name:"search",description:"Lookup"}]}, read);
await check({...list,name:"search"}, [discover,catalog], {status:"described",tool:{
  name:"search", description:"Lookup", inputSchema:{type:"object"}}}, read);
const calls = await check(call, [discover,{tools:[],nextCursor:"p2"},catalog,result],
  {status:"completed",name:"search",text:["found"],structuredContent:{count:1}}, [...read,"tools/list","tools/call"]);
assert.equal(calls[2].request.body.params.cursor, "p2");
assert.deepEqual(calls[3].request.body.params.arguments, call.arguments);
assert.equal(calls[3].request.body.params.name, "search");
await check({...call,name:"private"}, [], failed("invalid_input"), []);
await check({...call,name:"issue"}, [discover,catalog], failed("tool_unavailable"), read);
for (const annotations of [undefined, {}, {readOnlyHint:true,destructiveHint:true}, {readOnlyHint:true,destructiveHint:null}]) {
  await check(call, [discover,{tools:[{...search,annotations}]}], failed("tool_unavailable"), read);
}
await check({...call,arguments:{q:"é".repeat(33000)}}, [discover,catalog], failed("request_too_large"), read);
await check(call, [discover,{tools:[{...search,execution:{taskSupport:"required"}}]}], failed("tool_unavailable"), read);
await check(call, [discover,{tools:[search,search]}], failed("catalog_unavailable"), read);
await check(call, [discover,{tools:[search],nextCursor:"a"},{tools:[],nextCursor:"a"}],
  failed("catalog_unavailable"), [...read,"tools/list"]);
await check(call, [discover,catalog,{isError:true,content:result.content}], failed("tool_error"), invoke);
await check(call, [discover,catalog,{resultType:"input_required"}], failed("unsupported_result"), invoke);
await check(call, [discover,catalog,{content:[{type:"text",text:"a".repeat(150000)}]}], failed("result_too_large"), invoke);
for (const reply of [null, {override:{id:999}}, {override:{error:{message:"private"}}}]) {
  await check(call, [discover,catalog,reply], {status:"unknown",code:"call_unconfirmed"}, invoke);
}

// Streamable HTTP: one-message event streams with a notification first, and
// a last catalog page that ends with nextCursor: null.
{
  const replies = [discover, {tools:[], nextCursor:"p2"}, {...catalog, nextCursor:null}, result];
  let id = 0;
  const output = await run(call, {outbound: {async request() {
    id++;
    const reply = JSON.stringify({jsonrpc:"2.0", id, result:replies.shift()});
    return {status:200, headers:{"content-type":"text/event-stream"},
      body: `event: message\ndata: {"jsonrpc":"2.0","method":"notifications/progress","params":{}}\n\nevent: message\r\ndata: ${reply}\r\n\r\n`};
  }}});
  assert.deepEqual(output, {status:"completed",name:"search",text:["found"],structuredContent:{count:1}});
}

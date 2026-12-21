// The immutable Run definition prepends config. No value in input is a
// destination, HTTP header, credential, JSON-RPC method or client identity.
const object = x => x !== null && typeof x === "object" && !Array.isArray(x);
const failure = code => ({status: "failed", code});
const requestTooLarge = new Error("MCP request exceeds broker limit");

async function rpc(outbound, id, method, params = {}) {
  const body = {jsonrpc: "2.0", id, method, params: {...params, _meta: {
    "io.modelcontextprotocol/protocolVersion": config.protocol,
    "io.modelcontextprotocol/clientInfo": {name: "gregale-agent-mcp", version: "1"},
    "io.modelcontextprotocol/clientCapabilities": {}
  }}};
  // A direct Run task invocation can supply more input than RAP allows.
  if (Buffer.byteLength(JSON.stringify(body)) > config.requestBytes) throw requestTooLarge;
  const response = await outbound.request(config.integration, {method: "POST", path: config.path, body});
  const media = response.headers["content-type"]?.split(";")[0].trim().toLowerCase();
  if (response.status !== 200 || (media !== "application/json" && media !== "text/event-stream")) {
    throw new Error("unexpected MCP response");
  }
  // A Streamable HTTP server may answer with an event stream. Skip its
  // notifications and requests; only the response to this id counts.
  const stream = media === "text/event-stream";
  for (const text of stream ? events(response.body) : [response.body]) {
    let reply;
    try { reply = JSON.parse(text); } catch { throw new Error("invalid MCP response"); }
    if (stream && (!object(reply) || "method" in reply || reply.id !== id)) continue;
    if (reply?.jsonrpc !== "2.0" || reply.id !== id || "error" in reply || !object(reply.result)) {
      throw new Error("invalid MCP response");
    }
    return reply.result;
  }
  throw new Error("invalid MCP response");
}

// The data of each server-sent event, in order.
function events(body) {
  const out = [];
  let data = [];
  for (const line of String(body).split(/\r\n|\r|\n/)) {
    if (line === "") {
      if (data.length) out.push(data.join("\n"));
      data = [];
    } else if (line.startsWith("data:")) {
      data.push(line.slice(5).replace(/^ /, ""));
    }
  }
  if (data.length) out.push(data.join("\n"));
  return out;
}

// Read every page before deciding. A missing page or duplicate definition
// must not hide a change in authority. Hints can only narrow the allowlist.
async function catalog(request) {
  const server = await request("server/discover");
  if (!Array.isArray(server.supportedVersions) || !server.supportedVersions.includes(config.protocol) ||
      !object(server.capabilities?.tools)) throw new Error("tools unavailable");
  const seen = new Set(), cursors = new Set(), allowed = new Map();
  let cursor;
  for (let page = 0; page < config.pages; page++) {
    const result = await request("tools/list", cursor === undefined ? {} : {cursor});
    if (!Array.isArray(result.tools)) throw new Error("invalid catalog");
    for (const tool of result.tools) {
      if (!object(tool) || typeof tool.name !== "string") throw new Error("invalid tool");
      if (!config.tools.includes(tool.name)) continue;
      if (seen.has(tool.name)) throw new Error("ambiguous tool");
      seen.add(tool.name);
      if (tool.annotations?.readOnlyHint !== true ||
          (tool.annotations.destructiveHint !== undefined && tool.annotations.destructiveHint !== false) ||
          tool.execution?.taskSupport === "required" || tool.inputSchema?.type !== "object") continue;
      allowed.set(tool.name, {
        name: tool.name, description: typeof tool.description === "string" ? tool.description.slice(0, 256) : "",
        inputSchema: tool.inputSchema
      });
    }
    // A last page may omit nextCursor or send it as null.
    if (result.nextCursor === undefined || result.nextCursor === null) return allowed;
    cursor = result.nextCursor;
    if (typeof cursor !== "string" || !cursor || Buffer.byteLength(cursor) > config.cursorBytes || cursors.has(cursor)) {
      throw new Error("bad cursor");
    }
    cursors.add(cursor);
  }
  throw new Error("incomplete catalog");
}

export default async function(input, context) {
  if (!object(input) || !["list", "call"].includes(input.operation) ||
      (input.name !== undefined && !config.tools.includes(input.name)) ||
      (input.operation === "call" && (!input.name || !object(input.arguments))) ||
      (input.operation === "list" && input.arguments !== undefined)) return failure("invalid_input");
  let id = 0;
  const request = (method, params) => rpc(context.outbound, ++id, method, params);
  let tools;
  try {
    tools = await catalog(request);
  } catch {
    return failure("catalog_unavailable");
  }
  if (input.name && !tools.has(input.name)) return failure("tool_unavailable");
  if (input.operation === "list" && !input.name) {
    return {status: "listed", tools: Array.from(tools.values(), ({name, description}) => ({name, description}))};
  }
  let output;
  if (input.operation === "list") {
    output = {status: "described", tool: tools.get(input.name)};
  } else {
    try {
      const result = await request("tools/call", {name: input.name, arguments: input.arguments});
      if (result.isError === true) return failure("tool_error");
      if ((result.resultType !== undefined && result.resultType !== "complete") ||
          (result.isError !== undefined && result.isError !== false) ||
          !Array.isArray(result.content) || result.content.some(c => c?.type !== "text" || typeof c.text !== "string") ||
          (result.structuredContent !== undefined && !object(result.structuredContent))) {
        return failure("unsupported_result");
      }
      output = {status: "completed", name: input.name, text: result.content.map(c => c.text),
        structuredContent: result.structuredContent};
    } catch (err) {
      if (err === requestTooLarge) return failure("request_too_large");
      // A missing reply cannot establish whether the upstream received this call.
      return {status: "unknown", code: "call_unconfirmed"};
    }
  }
  return Buffer.byteLength(JSON.stringify(output)) > 128 * 1024 ? failure("result_too_large") : output;
}

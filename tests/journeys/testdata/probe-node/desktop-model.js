// The Anthropic Messages (POST /v1/messages) and OpenAI Responses (POST
// /v1/responses) stand-ins for desktop runs (TestSandboxDesktopRuns): a
// scripted model. A run sends its whole history
// with every call, so the next turn follows from how many the model already
// took; nothing is kept between calls. The goal carries the journey's
// e2e-marker, which the script types and answers. By model:
//   claude-e2e-desktop  looks, types in a terminal with a screenshot, types
//                       again around a wait, clicks off the screen, then
//                       answers how many screens and errors came back
//   claude-e2e-answer   answers a schema wrongly once, then with JSON
//   claude-e2e-slow     waits and looks, for ever
//   claude-e2e-help     asks a person for a CAPTCHA, types once they handed
//                       the desktop back, then answers
//   claude-e2e-files    a run that opened its own desktop: saves the marker in
//                       its output folder from a terminal, then answers; it
//                       answers files=off when the prompt names no such folder
//   claude-e2e-input    as claude-e2e-files, but it saves a copy of the
//                       /workspace/in/ file its goal names
//   claude-e2e-browser-signin  a browser run (TestSandboxBrowserRuns): loads
//                       the page, types the credential it is offered into the
//                       password field, then answers what the page shows
//   claude-e2e-browser-look    loads the page and answers its title
//   claude-e2e-browser-slow    loads the page and waits, for ever
//   claude-e2e-browser-price   (TestSandboxBrowserRecipes) types the goal's
//                       quantity, presses the page's price button and answers
//                       the total; it goes on from any page a recipe stopped at
//   gpt-e2e-desktop     OpenAI: looks, types in a terminal, clicks off the
//                       screen, then answers as claude-e2e-desktop does
// A history whose tool results do not match the calls is refused with 400,
// which fails the run with that message.

const maxBody = 16 * 1024 * 1024; // screenshots stay in the history

const member = (name, input = {}) => ({ name, input });
const tool = (name, input = {}) => ({ name, input, own: true });

function desktopTurn(turn, marker) {
  const file = "/tmp/e2e-desktop-run";
  return [
    [member("screenshot")],
    [
      member("mouse_move", { coordinate: [512, 384] }),
      member("type", { text: `echo ${marker} > ${file}` }),
      member("key", { text: "Return" }),
      member("type", { text: `echo two >> ${file}` }),
      member("key", { text: "Return" }),
      member("screenshot"),
    ],
    [
      member("type", { text: `echo three >> ${file}` }),
      member("wait", { duration: 1 }),
      member("key", { text: "Return" }),
      member("screenshot"),
    ],
    [
      member("left_click", { coordinate: [5000, 10] }),
      member("type", { text: `echo never >> ${file}` }),
    ],
  ][turn];
}

function helpTurn(turn) {
  return [
    [member("screenshot"), tool("request_help", { reason: "captcha" })],
    [
      member("type", { text: "echo after >> /tmp/e2e-desktop-help" }),
      member("key", { text: "Return" }),
      member("screenshot"),
    ],
  ][turn];
}

function filesTurn(turn, marker, input) {
  const save = input ? `mkdir -p /workspace/outputs && cp /workspace/${input} /workspace/outputs/` : `mkdir -p /workspace/outputs/q4 && echo ${marker} > /workspace/outputs/q4/leads.csv`;
  return [
    [member("screenshot"), member("key", { text: "ctrl+alt+t" }), member("wait", { duration: 4 }), member("screenshot")],
    [
      member("type", { text: save }),
      member("key", { text: "Return" }),
      member("wait", { duration: 1 }),
      member("screenshot"),
    ],
  ][turn];
}

// browserAnswer is a text view run's turn: its tools are Gregale's own, and
// every result is the page as text.
function browserAnswer(body, marker) {
  const seen = readHistory(body.messages);
  if (seen.problem) return seen;
  if (body.tools.some((t) => t.type)) return { problem: "a text view run offers a typed tool" };
  const say = (text) => ({ content: [{ type: "text", text }] });
  const call = (name, input) => ({
    content: [
      { type: "text", text: `Scripted turn ${seen.turns + 1}.` },
      { type: "tool_use", id: `toolu_${seen.turns}_0`, name, input },
    ],
  });
  if (seen.turns === 0) {
    const start = /Start with navigate to (https:\/\/\S+)/.exec(body.messages[0].content[0].text)?.[1];
    return start ? call("navigate", { url: start }) : { problem: "the goal names no start page" };
  }
  const results = body.messages.at(-1).content.filter((b) => b.type === "tool_result");
  const page = results.flatMap((b) => b.content).map((b) => b.text ?? "").join("\n");
  switch (body.model) {
    case "claude-e2e-browser-look":
      return say(`${marker} title=${/^Title: (.*)$/m.exec(page)?.[1]}`);
    case "claude-e2e-browser-slow":
      return call("wait", { seconds: 3 });
    case "claude-e2e-browser-price": {
      const total = /Total for [a-z ]+: \d+/.exec(page)?.[0];
      if (total) return say(`${marker} ${total}`);
      const refOf = (name) => Number(/"ref":\s*(\d+)/.exec(page.split("\n").find((line) => name.test(line)) ?? "")?.[1]);
      const typed = body.messages.some((m) => m.role === "assistant" && m.content.some((b) => b.type === "tool_use" && b.name === "type"));
      const quantity = /what (\d+) of/.exec(body.messages[0].content[0].text)?.[1];
      const ref = refOf(typed ? /"(Show|Get) price"/ : /"Quantity"/);
      if (!ref || !quantity) return { problem: `no quantity (${quantity}) or control on the page (typed: ${typed})` };
      return typed ? call("click", { ref }) : call("type", { ref, text: quantity });
    }
    case "claude-e2e-browser-signin": {
      if (seen.turns > 1) return say(`${marker} ${/signed-in:\d+:\d+/.exec(page)?.[0] ?? "not signed in"}`);
      const name = body.tools.find((t) => t.name === "type_secret")?.input_schema.properties.name.enum[0];
      const field = page.split("\n").find((line) => line.includes('"Password"'));
      const ref = Number(/"ref":\s*(\d+)/.exec(field ?? "")?.[1]);
      if (!name || !ref) return { problem: `no typed credential (${name}) or password field (${field})` };
      return call("type_secret", { ref, name, submit: true });
    }
  }
  return { problem: `no script for model ${body.model}` };
}

// readHistory counts what the platform sent back for the model's calls, or
// says what is wrong with it.
function readHistory(messages) {
  const seen = { turns: 0, screens: 0, errors: 0, notExecuted: 0, handedBack: 0 };
  for (let i = 1; i < messages.length; i++) {
    if (messages[i].role !== "assistant") continue;
    const calls = messages[i].content.filter((b) => b.type === "tool_use");
    if (calls.length === 0) continue; // a schema retry's answer
    seen.turns++;
    const results = (messages[i + 1]?.content ?? []).filter((b) => b.type === "tool_result");
    if (results.length !== calls.length) {
      return { problem: `turn ${seen.turns} made ${calls.length} calls and got ${results.length} results` };
    }
    for (const [k, call] of calls.entries()) {
      const result = results[k];
      if (result.tool_use_id !== call.id || result.toolset_name !== call.toolset_name) {
        return { problem: `turn ${seen.turns} result ${k + 1} is not for its call` };
      }
      if (result.is_error) seen.errors++;
      for (const block of result.content) {
        if (block.type === "text" && block.text.startsWith("Not executed")) seen.notExecuted++;
        if (block.type === "text" && block.text === "The person handed the desktop back.") seen.handedBack++;
        // "/9j/" is a JPEG's first bytes in base64.
        if (block.type === "image" && block.source.data.startsWith("/9j/")) seen.screens++;
      }
      if (call.name === "screenshot" && !result.is_error && !result.content.some((b) => b.type === "image")) {
        return { problem: `turn ${seen.turns}'s screenshot came back without an image` };
      }
    }
  }
  return seen;
}

function answer(body) {
  const goal = body.messages?.[0]?.content?.[0]?.text ?? "";
  const marker = /e2e-marker-[0-9a-f]{12}/.exec(goal)?.[0];
  if (!marker) return { problem: "the goal carries no e2e-marker" };
  if (String(body.model).startsWith("claude-e2e-browser-")) return browserAnswer(body, marker);
  if (!body.tools?.some((t) => String(t.type).startsWith("computer_toolset_"))) {
    return { problem: "the request offers no computer toolset" };
  }
  const seen = readHistory(body.messages);
  if (seen.problem) return seen;
  const text = (t) => ({ content: [{ type: "text", text: t }] });
  let calls;
  switch (body.model) {
    case "claude-e2e-desktop":
      calls = desktopTurn(seen.turns, marker);
      if (!calls) {
        return text(`${marker} screens=${seen.screens} errors=${seen.errors} not_executed=${seen.notExecuted}`);
      }
      break;
    case "claude-e2e-help":
      if (!body.tools.some((t) => t.name === "request_help")) return { problem: "the request offers no request_help" };
      calls = helpTurn(seen.turns);
      if (!calls) return text(`${marker} handed_back=${seen.handedBack} screens=${seen.screens} errors=${seen.errors}`);
      break;
    case "claude-e2e-files":
      if (!JSON.stringify(body.system ?? "").includes("/workspace/outputs")) return text(`${marker} files=off`);
      calls = filesTurn(seen.turns, marker);
      if (!calls) return text(`${marker} errors=${seen.errors} saved leads.csv`);
      break;
    case "claude-e2e-input": {
      const input = /in\/[a-z0-9]+\.csv/.exec(goal)?.[0];
      if (!input) return { problem: "the goal names no file in in/" };
      calls = filesTurn(seen.turns, marker, input);
      if (!calls) return text(`${marker} errors=${seen.errors} saved ${input}`);
      break;
    }
    case "claude-e2e-answer": {
      const last = JSON.stringify(body.messages.at(-1).content);
      return text(last.includes("does not match the schema") ? JSON.stringify({ marker, ok: true }) : "all done");
    }
    case "claude-e2e-slow":
      calls = [member("wait", { duration: 3 }), member("screenshot")];
      break;
    default:
      return { problem: `no script for model ${body.model}` };
  }
  return {
    content: [
      { type: "text", text: `Scripted turn ${seen.turns + 1}.` },
      ...calls.map((c, k) => ({
        type: "tool_use",
        id: `toolu_${seen.turns}_${k}`,
        name: c.name,
        ...(c.own ? {} : { toolset_name: "computer" }),
        input: c.input,
      })),
    ],
  };
}

function openAITurn(turn, marker) {
  const file = "/tmp/e2e-desktop-openai";
  return [
    [{ type: "screenshot" }],
    [
      { type: "move", x: 512, y: 384 },
      { type: "type", text: `echo ${marker} > ${file}` },
      { type: "keypress", keys: ["ENTER"] },
    ],
    [
      { type: "click", button: "left", x: 5000, y: 10 },
      { type: "type", text: `echo never >> ${file}` },
    ],
  ][turn];
}

// canonical is a value's JSON with sorted keys: the platform may store an
// item with its keys in another order.
const canonical = (value) =>
  JSON.stringify(value, (_, v) =>
    v && typeof v === "object" && !Array.isArray(v) ? Object.fromEntries(Object.entries(v).sort()) : v);

// openAIOutput is one Responses turn's output items. Every computer_call
// must have come back unchanged, after its encrypted reasoning, and be
// answered by one computer_call_output with a JPEG.
function openAIOutput(body) {
  if (body.model !== "gpt-e2e-desktop") return { problem: `no script for model ${body.model}` };
  const input = body.input ?? [];
  const marker = /e2e-marker-[0-9a-f]{12}/.exec(input[0]?.content?.[0]?.text ?? "")?.[0];
  if (!marker) return { problem: "the goal carries no e2e-marker" };
  if (body.store !== false || !body.include?.includes("reasoning.encrypted_content")) {
    return { problem: "the request is not stateless with encrypted reasoning" };
  }
  if (!body.tools?.some((t) => t.type === "computer")) return { problem: "the request offers no computer tool" };
  const calls = input.filter((it) => it.type === "computer_call");
  const outputs = input.filter((it) => it.type === "computer_call_output");
  const turn = calls.length;
  if (outputs.length !== turn) return { problem: `${turn} computer calls got ${outputs.length} outputs` };
  for (const [k, call] of calls.entries()) {
    const at = input.indexOf(call);
    if (canonical(call.actions) !== canonical(openAITurn(k, marker))) {
      return { problem: `computer call ${k + 1} did not come back unchanged` };
    }
    if (input[at - 1]?.type !== "reasoning" || input[at - 1].encrypted_content !== `sealed-${k}`) {
      return { problem: `computer call ${k + 1} lost its reasoning item` };
    }
    const out = outputs[k];
    if (out.call_id !== call.call_id || out.output?.type !== "computer_screenshot" ||
        !out.output.image_url?.startsWith("data:image/jpeg;base64,/9j/") || out.output.image_url.length < 4096) {
      return { problem: `computer call ${k + 1} was not answered with its screen` };
    }
  }
  const actions = openAITurn(turn, marker);
  if (!actions) {
    const notes = input.slice(1).filter((it) => it.role === "user").flatMap((it) => it.content.map((c) => c.text ?? ""));
    const failed = notes.filter((n) => n.startsWith("An action failed: ")).length;
    const skipped = notes.filter((n) => n === "1 later action(s) in that call were not run.").length;
    const answer = `${marker} screens=${outputs.length} errors=${failed} not_executed=${skipped}`;
    return { output: [{ type: "message", role: "assistant", content: [{ type: "output_text", text: answer }] }] };
  }
  return {
    output: [
      {
        type: "reasoning",
        id: `rs_${turn}`,
        summary: [{ type: "summary_text", text: `Scripted turn ${turn + 1}.` }],
        encrypted_content: `sealed-${turn}`,
      },
      { type: "computer_call", id: `cu_${turn}`, call_id: `call_${turn}`, pending_safety_checks: [], actions },
    ],
  };
}

export function fakeResponses(req, res) {
  serveModel(req, res, openAIOutput, (message) => ({ error: { type: "invalid_request_error", message } }), (turn) => ({
    id: "resp_e2e",
    object: "response",
    status: "completed",
    model: "gpt-e2e-desktop",
    output: turn.output,
    usage: { input_tokens: 12, output_tokens: 30, input_tokens_details: { cached_tokens: 4 } },
  }));
}

export function fakeMessages(req, res) {
  serveModel(req, res, answer, (message) => ({ type: "error", error: { type: "invalid_request_error", message } }), (turn) => ({
    id: "msg_e2e",
    type: "message",
    role: "assistant",
    model: "claude-e2e",
    content: turn.content,
    stop_reason: turn.content.some((b) => b.type === "tool_use") ? "tool_use" : "end_turn",
    usage: { input_tokens: 12, output_tokens: 30 },
  }));
}

// serveModel reads the request, plays the next turn and answers in the
// provider's shape.
function serveModel(req, res, play, errorBody, responseBody) {
  const send = (status, body) => {
    res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store" });
    res.end(JSON.stringify(body));
  };
  const refuse = (status, message) => send(status, errorBody(message));
  const chunks = [];
  let size = 0;
  req.on("data", (chunk) => {
    size += chunk.length;
    if (size <= maxBody) chunks.push(chunk);
  });
  req.on("end", () => {
    if (size > maxBody) return refuse(413, "the model stand-in reads at most 16 MiB");
    let turn;
    try {
      turn = play(JSON.parse(Buffer.concat(chunks).toString("utf8")));
    } catch (err) {
      return refuse(400, `the model stand-in could not read the request: ${err.message}`);
    }
    if (turn.problem) return refuse(400, `model stand-in: ${turn.problem}`);
    send(200, responseBody(turn));
  });
}

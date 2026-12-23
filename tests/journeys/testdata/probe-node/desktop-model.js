// The Anthropic Messages stand-in for desktop runs (POST /v1/messages,
// TestSandboxDesktopRuns): a scripted model. A run sends its whole history
// with every call, so the next turn follows from how many the model already
// took; nothing is kept between calls. The goal carries the journey's
// e2e-marker, which the script types and answers. By model:
//   claude-e2e-desktop  looks, types in a terminal with a screenshot, types
//                       again around a wait, clicks off the screen, then
//                       answers how many screens and errors came back
//   claude-e2e-answer   answers a schema wrongly once, then with JSON
//   claude-e2e-slow     waits and looks, for ever
// A history whose tool results do not match the calls is refused with 400,
// which fails the run with that message.

const maxBody = 16 * 1024 * 1024; // screenshots stay in the history

const member = (name, input = {}) => ({ name, input });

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

// readHistory counts what the platform sent back for the model's calls, or
// says what is wrong with it.
function readHistory(messages) {
  const seen = { turns: 0, screens: 0, errors: 0, notExecuted: 0 };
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
      if (result.tool_use_id !== call.id || result.toolset_name !== "computer") {
        return { problem: `turn ${seen.turns} result ${k + 1} is not for its call` };
      }
      if (result.is_error) seen.errors++;
      for (const block of result.content) {
        if (block.type === "text" && block.text.startsWith("Not executed")) seen.notExecuted++;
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
        toolset_name: "computer",
        input: c.input,
      })),
    ],
  };
}

export function fakeMessages(req, res) {
  const send = (status, body) => {
    res.writeHead(status, { "content-type": "application/json", "cache-control": "no-store" });
    res.end(JSON.stringify(body));
  };
  const refuse = (status, message) => send(status, { type: "error", error: { type: "invalid_request_error", message } });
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
      turn = answer(JSON.parse(Buffer.concat(chunks).toString("utf8")));
    } catch (err) {
      return refuse(400, `the model stand-in could not read the request: ${err.message}`);
    }
    if (turn.problem) return refuse(400, `model stand-in: ${turn.problem}`);
    send(200, {
      id: "msg_e2e",
      type: "message",
      role: "assistant",
      model: "claude-e2e",
      content: turn.content,
      stop_reason: turn.content.some((b) => b.type === "tool_use") ? "tool_use" : "end_turn",
      usage: { input_tokens: 12, output_tokens: 30 },
    });
  });
}

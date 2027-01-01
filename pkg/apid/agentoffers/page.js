// A customer's agents page (ADR-20261222164500 §9). Static: everything it
// shows comes from the same-origin JSON API. Agents write results, file
// names and approval summaries, so all text goes through textContent and
// nothing here parses HTML; the page's policy refuses it too.
"use strict";

(function () {
  const base = "/v1/customer-agents";
  const pollMs = 4000;
  const chargeWaitMs = 15 * 60 * 1000;
  const names = { github: "GitHub", gmail: "Gmail", google_drive: "Google Drive", linear: "Linear", notion: "Notion", slack: "Slack" };
  const providers = { openai: "OpenAI", anthropic: "Anthropic" };
  const states = { queued: "Waiting", running: "Running", succeeded: "Done", failed: "Failed", timed_out: "Timed out", cancelled: "Cancelled" };
  const $ = (id) => document.getElementById(id);
  let session = null;
  let gateAct = null; // what the gate's button does
  let homeURL = ""; // the seller's page where new links come from
  let seller = new URLSearchParams(location.search).get("seller") || ""; // whose public page this is
  let payment = null; // how a customer who signed up may pay
  // The widget is this page in a frame on the seller's own site
  // (ADR-20261231165000). It holds its session itself and leaves out what a
  // site could draw something over.
  const widget = document.documentElement.hasAttribute("data-widget");
  const widgetKey = new URLSearchParams(location.search).get("key") || "";
  const selfBase = widget ? "/widget/self" : "/self";
  let token = ""; // the widget's session
  let site = null; // the page around the widget: its port, origin and what it said
  let timer = 0;
  let shown = 0; // counts views, so a late answer cannot draw over a newer one

  // --- the DOM -----------------------------------------------------------

  function el(tag, props, ...children) {
    const node = document.createElement(tag);
    Object.assign(node, props || {});
    node.append(...children.filter((c) => c !== null && c !== undefined));
    return node;
  }

  function fail(text) {
    $("error").textContent = text || "";
    $("error").hidden = !text;
  }

  function show(id) {
    for (const view of ["gate", "public", "home", "run", "chat"]) $(view).hidden = view !== id;
    if (id !== "chat") return;
    const visitor = Boolean(session && session.visitor);
    $("chat-back").hidden = visitor;
    if (!visitor) return;
    // Under a visitor's conversation is the way to go on with it.
    if ($("chat").nextElementSibling !== $("public")) $("chat").after($("public"));
    $("public").hidden = false;
    $("public-list").hidden = true;
  }

  // gate shows a message instead of the page, with a button when there is
  // something to press.
  function gate(title, text, label, act) {
    clearTimeout(timer);
    shown++;
    $("gate-title").textContent = title;
    $("gate-text").textContent = text;
    $("open").textContent = label || "";
    $("open").hidden = !act;
    gateAct = act || null;
    const back = act ? null : outside(homeURL, "Get a new link");
    $("gate-home").replaceChildren(...(back ? [back] : []));
    $("gate-home").hidden = !back;
    $("sign-out").hidden = true;
    show("gate");
  }

  // outside is a link to the seller's https page, null for anything else.
  function outside(raw, label, tab) {
    try {
      const url = new URL(raw);
      if (url.protocol === "https:") return el("a", { href: url.href, rel: "noreferrer", target: tab ? "_blank" : "", textContent: label });
    } catch (e) {
      // Not a link: the message stands alone.
    }
    return null;
  }

  // alertLine is a hidden line that say() fills when something went wrong.
  function alertLine() {
    const node = el("p", { className: "error", hidden: true });
    node.setAttribute("role", "alert");
    return node;
  }

  function say(node, message) {
    node.textContent = message;
    node.hidden = !message;
  }

  function facts(list, rows) {
    list.replaceChildren(...rows.filter(Boolean).flatMap(([name, value]) => [el("dt", { textContent: name }), el("dd", { textContent: value })]));
  }

  // --- the API -----------------------------------------------------------

  async function call(method, path, body) {
    const headers = {};
    // The browser names a form's own type, with the boundary of its parts.
    const files = body instanceof FormData;
    if (body !== undefined && !files) headers["Content-Type"] = "application/json";
    if (widget && token) headers["X-Gregale-Widget"] = token;
    else if (method !== "GET" && session) headers["X-Gregale-CSRF"] = session.csrf_token;
    let res;
    try {
      res = await fetch(base + path, { method: method, headers: headers, body: body === undefined || files ? body : JSON.stringify(body),
        credentials: "same-origin", cache: "no-store" });
    } catch (e) {
      return { ok: false, status: 0, data: {}, error: "Could not reach the server. Check your connection and try again." };
    }
    let data = {};
    try {
      data = (await res.json()) || {};
    } catch (e) {
      data = {};
    }
    if (res.status === 401 && session) {
      const again = session.public;
      session = null;
      if (widget) {
        remember("");
        gate("Your session has ended", "Sign in again to go on.", "Go on", startWidget);
      } else if (again) gate("Your session has ended", "Sign in again with a link to your email.", "Sign in", () => signInAgain(again));
      else gate("Your session has ended", "Ask for a new link where you got the last one.");
    }
    return { ok: res.ok, status: res.status, data: data, error: res.ok ? "" : data.detail || "Something went wrong. Try again." };
  }

  const self = (method, path, body) => call(method, selfBase + path, body);
  const may = (what) => session !== null && session.scopes.includes("platform_tenant:agents:" + what);
  const runPath = (id) => "/agent-runs/" + encodeURIComponent(id);
  const chatPath = (id) => "/agent-conversations/" + encodeURIComponent(id);
  const agentPath = (agent, what) => "/agents/" + encodeURIComponent(agent.agent) + "/" + what;

  // --- values -----------------------------------------------------------

  function money(millicents) {
    return new Intl.NumberFormat(undefined, { style: "currency", currency: "USD", maximumFractionDigits: 5 }).format(millicents / 100000);
  }

  const when = (iso) => new Date(iso).toLocaleString();
  const finished = (run) => run.state !== "queued" && run.state !== "running";
  const text = (value) => (typeof value === "string" ? value : JSON.stringify(value, null, 2));

  function stateBadge(node, run) {
    const stopping = run.cancel_requested_at && !finished(run);
    node.textContent = stopping ? "Cancelling" : states[run.state] || run.state;
    node.className = "state " + (states[run.state] ? run.state : "");
  }

  function cost(run) {
    if (!run.charge) return "";
    if (run.charge.waived) return "Waived";
    return run.charge.amount_millicents ? money(run.charge.amount_millicents) : "No charge";
  }

  const checkText = { passed: "The result passed the seller's checks", failed: "The result did not pass the seller's checks",
    unavailable: "The result could not be checked" };
  const disputeText = { open: "You disputed this charge. It stays on your bill until the seller answers.",
    accepted: "The seller accepted your dispute. The run costs you nothing.", rejected: "The seller did not accept your dispute." };

  // --- the start form ---------------------------------------------------

  // field builds one input for a property of the agent's input_schema. read
  // returns the value to send, undefined when left empty, and throws on
  // text that cannot be one.
  function field(id, name, schema, required) {
    const label = schema.title || name;
    const type = Array.isArray(schema.type) ? schema.type.find((t) => t !== "null") : schema.type;
    const help = schema.description ? el("p", { className: "muted text", textContent: schema.description }) : null;
    let input;
    let read;
    if (Array.isArray(schema.enum) && schema.enum.length) {
      input = el("select", { id: id });
      if (!required || schema.default === undefined) input.append(el("option", { value: "", textContent: "Choose…" }));
      schema.enum.forEach((value, i) => input.append(el("option", { value: String(i), textContent: text(value), selected: value === schema.default })));
      read = () => (input.value === "" ? undefined : schema.enum[Number(input.value)]);
    } else if (type === "boolean") {
      input = el("input", { id: id, type: "checkbox", checked: schema.default === true });
      return { node: el("div", {}, el("label", { className: "check" }, input, label), help), read: () => input.checked };
    } else if (type === "integer" || type === "number") {
      input = el("input", { id: id, type: "number", step: type === "integer" ? "1" : "any" });
      if (typeof schema.minimum === "number") input.min = String(schema.minimum);
      if (typeof schema.maximum === "number") input.max = String(schema.maximum);
      if (typeof schema.default === "number") input.value = String(schema.default);
      read = () => (input.value === "" ? undefined : Number(input.value));
    } else if (type === "string") {
      const short = schema.format || (schema.maxLength && schema.maxLength <= 200);
      input = short ? el("input", { id: id, type: "text" }) : el("textarea", { id: id });
      if (typeof schema.default === "string") input.value = schema.default;
      read = () => (input.value === "" && !required ? undefined : input.value);
    } else {
      input = el("textarea", { id: id, spellcheck: false, placeholder: "JSON" });
      if (schema.default !== undefined) input.value = JSON.stringify(schema.default, null, 2);
      read = () => {
        if (input.value.trim() === "") return undefined;
        try {
          return JSON.parse(input.value);
        } catch (e) {
          throw new Error(label + " must be valid JSON.");
        }
      };
    }
    input.required = required;
    return { node: el("div", {}, el("label", { htmlFor: id, textContent: label + (required ? "" : " (optional)") }), help, input), read: read };
  }

  // inputFields asks for what the agent's input_schema names. read throws on
  // text that cannot be a value.
  function inputFields(agent, prefix) {
    const schema = agent.input_schema || {};
    const properties = Object.entries(schema.properties || {}).filter(([, p]) => p && typeof p === "object");
    const required = Array.isArray(schema.required) ? schema.required : [];
    const id = (i) => prefix + "-" + i;
    // A schema that lists no properties still takes an object: ask for it.
    const whole = properties.length ? null : field(id(0), "Input", { type: "object" }, false);
    const fields = properties.map(([name, p], i) => [name, field(id(i), name, p, required.includes(name))]);
    return {
      nodes: whole ? [whole.node] : fields.map(([, f]) => f.node),
      read: () => (whole ? whole.read() || {} : Object.fromEntries(fields.map(([name, f]) => [name, f.read()]).filter(([, v]) => v !== undefined))),
    };
  }

  // fileField lets the customer send files along. upload sends them once and
  // returns the upload's id; the same files are not sent again on a retry.
  function fileField(agent, prefix) {
    if (!agent.files || agent.files === "none") return { nodes: [], chosen: () => false, upload: async () => ({ ok: true, id: "" }) };
    const required = agent.files === "required";
    const input = el("input", { id: prefix + "-files", type: "file", multiple: true, required: required });
    let id = "";
    input.addEventListener("change", () => (id = ""));
    return {
      nodes: [el("div", {}, el("label", { htmlFor: input.id, textContent: "Files" + (required ? "" : " (optional)") }),
        el("p", { className: "muted", textContent: "At most 10 files and 25 MB together." }), input)],
      chosen: () => input.files.length > 0,
      forget: () => (id = ""),
      upload: async () => {
        if (id || !input.files.length) return { ok: true, id: id };
        const form = new FormData();
        for (const file of input.files) form.append("file", file, file.name);
        const res = await self("POST", agentPath(agent, "files"), form);
        if (res.ok) id = res.data.id;
        return { ok: res.ok, id: id, error: res.error };
      },
    };
  }

  // sayRefusal shows why a start was refused, with a way to a bigger plan
  // when that would help.
  function sayRefusal(node, res) {
    say(node, res.error);
    const upgrade = outside(res.data.upgrade_url, "See other plans", true);
    if (upgrade) node.append(" ", upgrade);
  }

  // sender keeps the same key on every retry of one submission, so a lost
  // answer cannot start, and charge for, a second run.
  function sender() {
    let key = "";
    let sent = "";
    return {
      key: (body) => {
        const now = JSON.stringify(body);
        if (!key || now !== sent) key = crypto.randomUUID();
        sent = now;
        return key;
      },
      done: () => (key = ""),
    };
  }

  function startForm(agent, index) {
    const prefix = "agent-" + index;
    const inputsOf = inputFields(agent, prefix);
    const files = fileField(agent, prefix);
    const problem = alertLine();
    const button = el("button", { type: "submit", textContent: "Start run" });
    // A schedule has no files, so an agent that needs some runs only now.
    const plan = planFields(prefix, agent.files !== "required" && !widget, (now) => (button.textContent = now ? "Start run" : "Save schedule"));
    const form = el("form", {}, ...inputsOf.nodes, ...files.nodes, plan.node, problem, button);
    const send = sender();
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      problem.hidden = true;
      let inputs;
      try {
        inputs = inputsOf.read();
      } catch (e) {
        say(problem, e.message);
        return;
      }
      const schedule = plan.read();
      if (schedule && files.chosen()) {
        say(problem, "A schedule cannot send files. Remove them, or run the agent now.");
        return;
      }
      if (schedule) {
        button.disabled = true;
        const res = await self("POST", agentPath(agent, "schedules"), { schedule: schedule, timezone: timezone(), inputs: inputs });
        button.disabled = false;
        if (res.ok) {
          details.open = false;
          await loadSchedules();
          $("schedules-section").scrollIntoView({ block: "nearest" });
        } else say(problem, res.error);
        return;
      }
      button.disabled = true;
      const res = await withFiles(files, async (id) => {
        const body = { inputs: inputs };
        if (id) body.files_id = id;
        return self("POST", agentPath(agent, "runs"), { ...body, dedupe_key: send.key(body) });
      });
      button.disabled = false;
      if (res.ok) {
        send.done();
        location.hash = "run=" + res.data.id;
        return;
      }
      sayRefusal(problem, res);
    });
    const details = el("details", {}, el("summary", { textContent: agent.files === "required" || widget ? "Start a run" : "Start or schedule a run" }), form);
    return details;
  }

  // withFiles uploads the chosen files, then starts with them.
  async function withFiles(files, start) {
    const up = await files.upload();
    if (!up.ok) return { ok: false, data: {}, error: up.error };
    const res = await start(up.id);
    // The upload expired: the next try sends the files again.
    if (!res.ok && up.id && res.data.code === "agent_files_not_found") files.forget();
    return res;
  }

  function chatPrice(agent) {
    if (agent.chat_pricing !== "conversation") return "Each message is one run.";
    return "A conversation costs " + money(agent.pricing.price_millicents || 0) + " once, for up to " + agent.chat_messages_max +
      (agent.chat_messages_max === 1 ? " message." : " messages.") + " You pay when you get your first answer.";
  }

  function chatForm(agent, index) {
    const prefix = "chat-" + index;
    const inputsOf = inputFields(agent, prefix);
    const files = fileField(agent, prefix);
    const message = el("textarea", { id: prefix + "-message", required: true });
    const problem = alertLine();
    const button = el("button", { type: "submit", textContent: "Send" });
    const send = sender();
    const form = el("form", {}, ...inputsOf.nodes, ...files.nodes, el("label", { htmlFor: message.id, textContent: "Your message" }), message,
      el("p", { className: "muted", textContent: chatPrice(agent) }), problem, button);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      say(problem, "");
      let inputs;
      try {
        inputs = inputsOf.read();
      } catch (e) {
        say(problem, e.message);
        return;
      }
      button.disabled = true;
      const res = await withFiles(files, async (id) => {
        const body = { inputs: inputs, message: message.value };
        if (id) body.files_id = id;
        return self("POST", agentPath(agent, "conversations"), { ...body, dedupe_key: send.key(body) });
      });
      button.disabled = false;
      if (res.ok) {
        send.done();
        location.hash = "chat=" + res.data.id;
        return;
      }
      sayRefusal(problem, res);
    });
    return el("details", {}, el("summary", { textContent: "Start a conversation" }), form);
  }

  // --- schedules --------------------------------------------------------

  const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
  const timezone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

  // planFields asks when to run. read returns a cron expression, empty for
  // a run now.
  function planFields(id, repeats, changed) {
    const often = el("select", { id: id + "-when" }, ...[["now", "Now"], ["hour", "Every hour"], ["day", "Every day"], ["week", "Every week"], ["month", "Every month"]]
      .slice(0, repeats ? undefined : 1).map(([value, label]) => el("option", { value: value, textContent: label })));
    const day = el("select", { id: id + "-day" }, ...weekdays.map((name, i) => el("option", { value: String(i), textContent: name, selected: i === 1 })));
    const date = el("input", { id: id + "-date", type: "number", min: "1", max: "28", step: "1", value: "1", required: true });
    const time = el("input", { id: id + "-time", type: "time", value: "09:00", required: true });
    const part = (input, label) => el("div", {}, el("label", { htmlFor: input.id, textContent: label }), input);
    const parts = { day: part(day, "Day"), date: part(date, "Day of the month"), time: part(time, "Time (" + timezone() + ")") };
    const update = () => {
      parts.day.hidden = often.value !== "week";
      parts.date.hidden = often.value !== "month";
      parts.time.hidden = often.value === "now" || often.value === "hour";
      // A hidden field must not stop the form.
      date.disabled = parts.date.hidden;
      time.disabled = parts.time.hidden;
      changed(often.value === "now");
    };
    often.addEventListener("change", update);
    update();
    return {
      node: el("fieldset", { hidden: !repeats }, part(often, "When"), parts.day, parts.date, parts.time),
      read: () => {
        const [hour, minute] = time.value.split(":").map(Number);
        const at = minute + " " + hour;
        return { now: "", hour: new Date().getMinutes() + " * * * *", day: at + " * * *", week: at + " * * " + day.value, month: at + " " + Number(date.value) + " * *" }[often.value];
      },
    };
  }

  // planText reads the expressions planFields writes; others show as they are.
  function planText(schedule) {
    const [minute, hour, date, month, day] = schedule.schedule.split(" ");
    const number = (value) => /^\d+$/.test(value);
    const zone = schedule.timezone === timezone() ? "" : " (" + schedule.timezone + ")";
    if (!number(minute) || month !== "*") return schedule.schedule + zone;
    if (hour === "*" && date === "*" && day === "*") return "Every hour at minute " + minute + zone;
    if (!number(hour)) return schedule.schedule + zone;
    const at = " at " + hour.padStart(2, "0") + ":" + minute.padStart(2, "0") + zone;
    if (date === "*" && day === "*") return "Every day" + at;
    if (date === "*" && number(day)) return "Every " + weekdays[Number(day) % 7] + at;
    if (number(date) && day === "*") return "Every month on day " + date + at;
    return schedule.schedule + zone;
  }

  const refusals = {
    agent_connection_required: "an account must be connected first",
    agent_customer_key_required: "your model key is missing",
    agent_customer_limit: "you reached one of your limits",
    agent_starts_busy: "the agent was busy",
    agent_schedule_run_unfinished: "the run before it had not finished",
    agent_spend_held: "your spending is on hold",
    agent_payment_required: "you had no free runs left",
    agent_starts_paused: "new runs were paused",
    agent_not_in_plan: "your plan does not include the agent",
    agent_inputs_invalid: "what you entered no longer fits the agent",
  };

  function scheduleStatus(schedule) {
    const missed = schedule.last_refusal ? "Last time did not run: " + (refusals[schedule.last_refusal] || "the agent could not start") : "";
    if (schedule.state === "active") return ["Next: " + when(schedule.next_run_at), missed];
    const why = { failing: "Paused because its last runs failed", refused: "Paused because it could not start" }[schedule.paused_reason] || "Paused";
    return [why, missed];
  }

  function scheduleRow(schedule) {
    const problem = alertLine();
    const act = async (button, method, body) => {
      button.disabled = true;
      const res = await self(method, "/agent-schedules/" + encodeURIComponent(schedule.id), body);
      button.disabled = false;
      if (res.ok) loadSchedules();
      else say(problem, res.error);
    };
    const paused = schedule.state === "paused";
    const toggle = el("button", { type: "button", className: "quiet", textContent: paused ? "Resume" : "Pause" });
    const remove = el("button", { type: "button", className: "quiet", textContent: "Delete" });
    toggle.onclick = () => act(toggle, "PUT", { paused: !paused });
    remove.onclick = () => act(remove, "DELETE");
    return el("li", {}, el("h3", { textContent: schedule.title }), el("p", { className: "muted", textContent: [planText(schedule), ...scheduleStatus(schedule)].filter(Boolean).join(" · ") }),
      problem, may("run") ? el("div", { className: "buttons" }, toggle, remove) : null);
  }

  async function loadSchedules() {
    const view = shown;
    const res = await self("GET", "/agent-schedules");
    if (view !== shown) return;
    if (!res.ok) {
      fail(res.error);
      return;
    }
    $("schedules").replaceChildren(...res.data.items.map(scheduleRow));
    $("schedules-section").hidden = res.data.items.length === 0;
  }

  // --- accounts at providers --------------------------------------------

  const connectionStates = { connected: "Connected", not_connected: "Not connected", reconnect: "Connect again", more_access: "Needs more access" };

  function connectionCard(connection) {
    const problem = alertLine();
    const badge = el("span", { className: "state", textContent: connectionStates[connection.state] || connection.state });
    const lines = [];
    if (connection.agents.length) lines.push("For " + connection.agents.join(", "));
    if (connection.connected_at && connection.state === "connected") lines.push("connected " + when(connection.connected_at));
    const buttons = [];
    if (may("connect")) {
      const path = "/agent-connections/" + encodeURIComponent(connection.provider);
      if (connection.can_connect && connection.state !== "connected") {
        const connect = el("button", { type: "button", textContent: "Connect " + connection.name });
        connect.onclick = async () => {
          connect.disabled = true;
          const res = await self("POST", path);
          if (res.ok) {
            location.assign(res.data.url);
            return;
          }
          connect.disabled = false;
          say(problem, res.error);
        };
        buttons.push(connect);
      }
      if (connection.state !== "not_connected") {
        const end = el("button", { type: "button", className: "quiet", textContent: "Disconnect" });
        end.onclick = async () => {
          end.disabled = true;
          const res = await self("DELETE", path);
          end.disabled = false;
          if (res.ok) home();
          else say(problem, res.error);
        };
        buttons.push(end);
      }
    }
    const missing = !connection.can_connect && connection.agents.length && connection.state !== "connected";
    return el("div", { className: "item" }, el("div", { className: "row" }, el("h3", { textContent: connection.name }), badge),
      lines.length ? el("p", { className: "muted", textContent: lines.join(" · ") }) : null,
      connection.allows.length ? el("ul", {}, ...connection.allows.map((line) => el("li", { textContent: line }))) : null,
      missing ? el("p", { className: "muted", textContent: "The seller has not set this up yet." }) : null,
      problem, el("div", { className: "buttons" }, ...buttons));
  }

  async function loadConnections() {
    const view = shown;
    const res = await self("GET", "/agent-connections");
    if (view !== shown) return;
    if (!res.ok) {
      fail(res.error);
      return;
    }
    $("connections").replaceChildren(...res.data.items.map(connectionCard));
    $("connections-section").hidden = res.data.items.length === 0;
  }

  // --- emails -----------------------------------------------------------

  async function loadEmail() {
    const view = shown;
    const res = await self("GET", "/agent-email");
    if (view !== shown) return;
    if (!res.ok && res.status !== 404) {
      fail(res.error);
      return;
    }
    $("email").replaceChildren(emailForm(res.ok ? res.data : null));
    $("email-section").hidden = false;
  }

  function emailForm(stored) {
    const input = el("input", { id: "email-address", type: "email", autocomplete: "email", required: true, value: stored ? stored.email : "" });
    const runs = el("select", { id: "email-runs" }, el("option", { value: "scheduled", textContent: "Scheduled runs" }),
      el("option", { value: "all", textContent: "Every run you start", selected: Boolean(stored) && stored.runs === "all" }));
    const problem = alertLine();
    const status = !stored ? "" : stored.confirmed ? "Emails go to " + stored.email + "." : "Open the link sent to " + stored.email + " to confirm it. Save again to send another.";
    const act = async (method, body) => {
      const res = await self(method, "/agent-email", body);
      if (res.ok) loadEmail();
      else say(problem, res.error);
    };
    const remove = stored ? el("button", { type: "button", className: "quiet", textContent: "Remove", onclick: () => act("DELETE") }) : null;
    const form = el("form", {}, status ? el("p", { textContent: status }) : null, el("label", { htmlFor: input.id, textContent: "Email address" }), input,
      el("label", { htmlFor: runs.id, textContent: "Tell me about" }), runs, problem,
      el("div", { className: "buttons" }, el("button", { type: "submit", textContent: "Save" }), remove));
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      act("PUT", { email: input.value.trim(), runs: runs.value });
    });
    return form;
  }

  // --- webhook ----------------------------------------------------------

  const webhookEvents = [["platform_tenant.agent_run.finished", "A run finished"], ["platform_tenant.agent_schedule.paused", "A schedule was paused"],
    ["platform_tenant.agent_limit.reached", "You reached a limit"], ["platform_tenant.agent_charge.dispute_decided", "The seller answered a dispute"]];

  async function loadWebhook() {
    const view = shown;
    const res = await self("GET", "/agent-webhook");
    if (view !== shown) return;
    if (!res.ok && res.status !== 404) {
      fail(res.error);
      return;
    }
    $("webhook").replaceChildren(webhookForm(res.ok ? res.data : null));
    $("webhook-section").hidden = false;
  }

  function webhookForm(stored) {
    const input = el("input", { id: "webhook-url", type: "url", required: true, placeholder: "https://", value: stored ? stored.url : "" });
    const boxes = webhookEvents.map(([id]) => el("input", { type: "checkbox", value: id, checked: !stored || stored.events.includes(id) }));
    const problem = alertLine();
    const form = el("form", {}, el("p", { className: "muted", textContent: "Each event is a signed POST request to your address. " +
        (stored ? "Saving again makes a new signing secret; the old one stops working." : "You get its signing secret once, after you save.") }),
      el("label", { htmlFor: input.id, textContent: "Address" }), input,
      ...boxes.map((box, i) => el("label", { className: "check" }, box, webhookEvents[i][1])), problem,
      el("div", { className: "buttons" }, el("button", { type: "submit", textContent: "Save" }),
        stored ? el("button", { type: "button", className: "quiet", textContent: "Remove", onclick: async () => {
          const res = await self("DELETE", "/agent-webhook");
          if (res.ok) loadWebhook();
          else say(problem, res.error);
        } }) : null));
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      say(problem, "");
      const events = boxes.filter((b) => b.checked).map((b) => b.value);
      if (!events.length) {
        say(problem, "Choose at least one event.");
        return;
      }
      const res = await self("PUT", "/agent-webhook", { url: input.value.trim(), events: events });
      if (!res.ok) {
        say(problem, res.error);
        return;
      }
      $("webhook").replaceChildren(el("p", { textContent: "Saved. Copy the signing secret now; it is not shown again." }), el("pre", { textContent: res.data.secret }),
        el("button", { type: "button", className: "quiet", textContent: "I stored it", onclick: loadWebhook }));
    });
    return form;
  }

  // --- home -------------------------------------------------------------

  function priceLines(pricing) {
    if (pricing.model !== "usage") {
      const price = money(pricing.price_millicents || 0) + " per successful run";
      return pricing.charge_failed_checks ? [price, "A result that fails the seller's checks costs what the run used, never more than that price"] : [price];
    }
    const most = typeof pricing.max_run_millicents === "number" ? "Priced by use, at most " + money(pricing.max_run_millicents) + " a run" : "Priced by use";
    const lines = [most, pricing.charge_failed_runs ? "Runs that fail or are cancelled are charged for what they used" : "Only successful runs are charged"];
    if (pricing.charge_failed_checks !== pricing.charge_failed_runs) {
      lines.push(pricing.charge_failed_checks ? "A result that fails the seller's checks is charged too" : "A result that fails the seller's checks is free");
    }
    return lines;
  }

  // trialEnded: the customer signed up itself, used the agent's free runs and
  // may not pay yet. An agent that never charges needs no free runs.
  const freeOnly = () => payment !== null && (payment.standing === "trial" || payment.standing === "held");
  const charges = (pricing) => (pricing.model === "usage" ? pricing.max_run_millicents !== 0 : Boolean(pricing.price_millicents));
  const trialEnded = (agent) => freeOnly() && !agent.trial_runs_left && charges(agent.pricing);
  const paidWhen = () => (payment.can_save_card ? "Paid runs start when you save a card." : "Paid runs start when the seller approves you.");

  function agentCard(agent, index) {
    const lines = priceLines(agent.pricing);
    if (agent.trial_runs_left) lines.unshift(agent.trial_runs_left === 1 ? "Your next run is free" : "Your next " + agent.trial_runs_left + " runs are free");
    if (agent.included_runs_per_month) lines.push(agent.included_runs_used + " of " + agent.included_runs_per_month + " included runs used this month");
    if (typeof agent.max_runs_per_day === "number") lines.push("Up to " + agent.max_runs_per_day + " runs a day");
    if (typeof agent.max_concurrent === "number") lines.push("Up to " + agent.max_concurrent + " at once");
    if (agent.model_key === "customer") lines.push("Runs on your own model key");
    const ready = agent.can_start && may("run") && !(agent.needs_connections || []).length && !trialEnded(agent);
    return el("section", { className: "card" }, el("h3", { textContent: agent.title }),
      agent.description ? el("p", { className: "text", textContent: agent.description }) : null,
      el("p", { className: "muted", textContent: lines.join(" · ") }),
      (agent.needs_connections || []).length ? el("p", { textContent: "Connect your " + agent.needs_connections.map((id) => names[id] || id).join(" and ") + " account " + (widget ? "on the full page" : "above") + " to use this agent." })
        : null,
      agent.can_start && trialEnded(agent) ? el("p", { textContent: "You have no free runs left. " + paidWhen() }) : null,
      ready && agent.chat ? chatForm(agent, index) : null, ready ? startForm(agent, index) : null);
  }

  function runRow(run) {
    const badge = el("span");
    stateBadge(badge, run);
    return el("li", {}, el("div", { className: "row" }, el("a", { href: "#run=" + run.id, textContent: run.title || run.agent }), badge),
      el("span", { className: "muted", textContent: [when(run.queued_at), run.scheduled ? "Scheduled" : "", run.conversation_id ? "Conversation" : "", cost(run)].filter(Boolean).join(" · ") }));
  }

  async function loadRuns(before) {
    const view = shown;
    const res = await self("GET", "/agent-runs?limit=20" + (before ? "&before=" + encodeURIComponent(before) : ""));
    if (view !== shown) return;
    if (!res.ok) {
      fail(res.error);
      return;
    }
    const rows = res.data.items.map(runRow);
    if (before) $("runs").append(...rows);
    else $("runs").replaceChildren(...(rows.length ? rows : [el("li", { className: "muted", textContent: "No runs yet." })]));
    $("more").hidden = !res.data.next_before;
    $("more").onclick = () => loadRuns(res.data.next_before);
  }

  function chatRow(chat) {
    return el("li", {}, el("div", { className: "row" }, el("a", { href: "#chat=" + chat.id, textContent: chat.title }),
      el("span", { className: "state", textContent: chat.state === "working" ? "Answering" : "Open" })),
      el("span", { className: "muted", textContent: when(chat.last_message_at || chat.created_at) }));
  }

  async function loadChats(before) {
    const view = shown;
    const res = await self("GET", "/agent-conversations?limit=10" + (before ? "&before=" + encodeURIComponent(before) : ""));
    if (view !== shown) return;
    if (!res.ok) {
      fail(res.error);
      return;
    }
    const rows = res.data.items.map(chatRow);
    if (before) $("chats").append(...rows);
    else $("chats").replaceChildren(...rows);
    if (!before) $("chats-section").hidden = rows.length === 0;
    $("more-chats").hidden = !res.data.next_before;
    $("more-chats").onclick = () => loadChats(res.data.next_before);
  }

  function drawUsage(usage) {
    facts($("usage"), [
      ["Runs", String(usage.runs)],
      ["Charged", money(usage.charged_millicents)],
      may("run") && ["Runs you start", money(usage.started.charged_millicents + usage.started.reserved_millicents) + " of " + money(usage.started.limit_millicents) + " limit"],
    ]);
  }

  async function loadKeys() {
    const view = shown;
    const res = await self("GET", "/agent-model-keys");
    if (view !== shown) return;
    if (!res.ok) {
      fail(res.error);
      return;
    }
    $("keys").replaceChildren(...Object.entries(providers).map(([id, name]) => keyForm(id, name, res.data.items.find((k) => k.provider === id))));
    $("keys-section").hidden = false;
  }

  function keyForm(id, name, stored) {
    const input = el("input", { id: "key-" + id, type: "password", autocomplete: "off", spellcheck: false, required: true });
    const problem = el("p", { className: "error", hidden: true });
    problem.setAttribute("role", "alert");
    const act = async (method, body) => {
      const res = await self(method, "/agent-model-keys/" + id, body);
      input.value = "";
      if (res.ok) {
        loadKeys();
        return;
      }
      problem.textContent = res.error;
      problem.hidden = false;
    };
    const remove = stored ? el("button", { type: "button", className: "quiet", textContent: "Remove", onclick: () => act("DELETE") }) : null;
    const form = el("form", {}, el("label", { htmlFor: input.id, textContent: name + " API key" }),
      el("p", { className: "muted", textContent: stored ? "Stored " + when(stored.updated_at) + ". Enter another to replace it." : "None stored." }),
      input, problem, el("div", { className: "buttons" }, el("button", { type: "submit", textContent: stored ? "Replace" : "Store" }), remove));
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      act("PUT", { key: input.value });
    });
    return form;
  }

  async function home() {
    const view = ++shown;
    clearTimeout(timer);
    fail("");
    const [agents, usage, paying] = await Promise.all([self("GET", "/agents"), widget ? null : self("GET", "/agent-usage"), session.standing ? self("GET", "/payment") : null]);
    if (view !== shown) return;
    if (!agents.ok || (usage && !usage.ok) || (paying && !paying.ok)) {
      fail(agents.error || (usage && usage.error) || paying.error);
      return;
    }
    payment = paying && paying.data;
    if (usage) drawUsage(usage.data);
    if (!widget) drawPayment();
    const cards = agents.data.items.filter(wanted).map(agentCard);
    $("agents").replaceChildren(...(cards.length ? cards : [el("p", { className: "card muted", textContent: "Your plan has no agents." })]));
    show("home");
    loadRuns("");
    loadChats("");
    if (widget) return;
    loadConnections();
    loadSchedules();
    if (may("run")) loadEmail();
    if (may("run")) loadWebhook();
    if (may("keys")) loadKeys();
  }

  // --- one run ----------------------------------------------------------

  function eventText(event) {
    if (event.type === "cancel_requested") return "Cancel requested";
    if (event.type === "approval_requested") return "Asked for your decision";
    if (event.type === "approval_closed") return "Decision closed";
    return states[event.state] || event.state || event.type;
  }

  async function loadEvents(id, after) {
    const items = [];
    for (let page = 0; page < 20; page++) {
      const res = await self("GET", runPath(id) + "/events?limit=100&after=" + after);
      if (!res.ok || res.data.next_after === after) break;
      items.push(...res.data.items);
      after = res.data.next_after;
    }
    return { items: items, after: after };
  }

  function approvalCard(id, approval, refresh) {
    const problem = el("p", { className: "error", hidden: true });
    problem.setAttribute("role", "alert");
    const buttons = ["approve", "deny"].map((decision) =>
      el("button", { type: "button", className: decision === "deny" ? "quiet" : "", textContent: decision === "deny" ? "Deny" : "Approve" }));
    ["approve", "deny"].forEach((decision, i) => {
      buttons[i].onclick = async () => {
        buttons.forEach((b) => (b.disabled = true));
        const res = await self("POST", runPath(id) + "/approvals/" + encodeURIComponent(approval.id), { decision: decision });
        if (res.ok) {
          refresh();
          return;
        }
        buttons.forEach((b) => (b.disabled = false));
        problem.textContent = res.error;
        problem.hidden = false;
      };
    });
    if (widget) buttons.splice(0, 2, el("button", { type: "button", textContent: "Decide on the full page", onclick: () => openFull(problem) }));
    return el("div", {}, el("h3", { textContent: approval.tool }), el("pre", { textContent: approval.arguments_summary }),
      approval.arguments_incomplete ? el("p", { className: "error", textContent: "This is not everything the call sends. Approve it only if you trust it without seeing the rest." }) : null,
      el("p", { className: "muted", textContent: "Expires " + when(approval.expires_at) }), problem, el("div", { className: "buttons" }, ...buttons));
  }

  async function loadOutputs(id, view) {
    const res = await self("GET", runPath(id) + "/outputs");
    if (view !== shown) return false;
    if (!res.ok) {
      fail(res.error);
      return false;
    }
    const result = res.data.result;
    const none = result === undefined || result === null;
    $("result").textContent = none ? (res.data.files.length ? "" : "The run left no result.") : text(result);
    $("files").replaceChildren(...res.data.files.map((file) => el("li", {},
      fileLink(runPath(id) + "/outputs/files/" + file.name.split("/").map(encodeURIComponent).join("/"), file.name),
      " ", el("span", { className: "muted", textContent: file.size.toLocaleString() + " bytes" }))));
    $("result-section").hidden = false;
    return true;
  }

  // fileLink downloads a file. A link cannot send the widget's session, so
  // there the script fetches it.
  function fileLink(path, name) {
    const last = name.split("/").pop();
    if (!widget) return el("a", { href: base + selfBase + path, download: last, textContent: name });
    const button = el("button", { type: "button", className: "link", textContent: name });
    button.onclick = async () => {
      button.disabled = true;
      try {
        const res = await fetch(base + selfBase + path, { headers: { "X-Gregale-Widget": token }, credentials: "same-origin", cache: "no-store" });
        if (!res.ok) throw new Error(String(res.status));
        const url = URL.createObjectURL(await res.blob());
        el("a", { href: url, download: last }).click();
        setTimeout(() => URL.revokeObjectURL(url), 60000);
      } catch (e) {
        fail("The file could not be downloaded. Try again.");
      }
      button.disabled = false;
    };
    return button;
  }

  async function showRun(id) {
    const view = ++shown;
    clearTimeout(timer);
    fail("");
    $("events").replaceChildren();
    $("dispute-reason").value = "";
    $("approvals").replaceChildren();
    for (const part of ["result-section", "approvals-section", "inputs-section", "rating-section", "dispute-section", "cancel"]) $(part).hidden = true;
    let after = 0;
    let waiting = "";
    let drawn = false;
    let busy = false;
    let again = false;
    let rated = false; // the rating is drawn once, so a reload keeps what is being typed

    // One load at a time: two at once would draw the same events twice and
    // each leave a timer. A call during a load makes it load once more.
    async function refresh() {
      if (view !== shown) return;
      again = true;
      if (busy) return;
      busy = true;
      try {
        while (again && view === shown) {
          again = false;
          clearTimeout(timer);
          await load();
        }
      } finally {
        busy = false;
      }
    }

    async function load() {
      const run = await self("GET", runPath(id));
      if (view !== shown) return;
      if (!run.ok) {
        fail(run.error);
        // A missing run stays missing; anything else may pass.
        if (run.status !== 404) timer = setTimeout(refresh, pollMs * 3);
        return;
      }
      fail("");
      drawRun(run.data);
      show("run");
      const events = await loadEvents(id, after);
      if (view !== shown) return;
      after = events.after;
      $("events").append(...events.items.map((e) => el("li", {}, eventText(e) + " ", el("span", { className: "muted", textContent: when(e.at) }))));
      if (may("approve")) await drawApprovals();
      if (view !== shown) return;
      const done = finished(run.data);
      if (done && !drawn) drawn = await loadOutputs(id, view);
      // A run is charged within minutes of finishing.
      const settled = done && drawn && (run.data.charge || Date.now() - new Date(run.data.finished_at) > chargeWaitMs);
      if (view === shown && !settled) timer = setTimeout(refresh, done ? pollMs * 5 : pollMs);
    }

    function drawRun(run) {
      $("run-title").textContent = run.title || run.agent;
      stateBadge($("run-state"), run);
      facts($("run-facts"), [["Requested", when(run.queued_at)], run.started_at && ["Started", when(run.started_at)],
        run.finished_at && ["Finished", when(run.finished_at)], cost(run) && ["Charge", cost(run)],
        checkText[run.outcome_check_status] && ["Checks", checkText[run.outcome_check_status]]]);
      if (run.conversation_id) $("run-facts").append(el("dt", { textContent: "Conversation" }), el("dd", {}, el("a", { href: "#chat=" + run.conversation_id, textContent: "Open" })));
      $("cancel").hidden = finished(run) || !run.started_by_customer || Boolean(run.cancel_requested_at) || !may("run");
      $("cancel").onclick = async () => {
        $("cancel").disabled = true;
        const res = await self("DELETE", runPath(id));
        $("cancel").disabled = false;
        if (view !== shown) return;
        if (res.ok) refresh();
        else fail(res.error);
      };
      if (run.inputs) $("inputs").textContent = text(run.inputs);
      $("sent-files").replaceChildren(...(run.files || []).map((f) => el("li", { textContent: f.name + " (" + f.size.toLocaleString() + " bytes)" })));
      $("inputs-section").hidden = !run.inputs;
      if (run.can_rate && !rated) drawRating(run.rating);
      drawDispute(run.charge || {});
    }

    // Redrawing leaves what is being typed alone.
    function drawDispute(charge) {
      const dispute = charge.dispute;
      const open = Boolean(charge.can_dispute) && may("run") && !widget;
      $("dispute-section").hidden = !dispute && !open;
      $("dispute-form").hidden = !open;
      $("dispute-facts").replaceChildren();
      $("dispute-note").textContent = dispute ? disputeText[dispute.state] : "Tell the seller why this run should cost nothing. You can do this once.";
      if (dispute) facts($("dispute-facts"), [["You wrote", dispute.reason], dispute.reply && ["The seller replied", dispute.reply]]);
      $("dispute-form").onsubmit = async (event) => {
        event.preventDefault();
        $("dispute-send").disabled = true;
        const res = await self("POST", runPath(id) + "/dispute", { reason: $("dispute-reason").value.trim() });
        $("dispute-send").disabled = false;
        if (view !== shown) return;
        if (res.ok) {
          $("dispute-reason").value = "";
          drawRun(res.data);
        } else $("dispute-note").textContent = res.error;
      };
    }

    function drawRating(rating) {
      rated = true;
      const mark = () => {
        $("rate-yes").setAttribute("aria-pressed", String(Boolean(rating) && rating.positive));
        $("rate-no").setAttribute("aria-pressed", String(Boolean(rating) && !rating.positive));
        $("rating-form").hidden = !rating || !may("run");
      };
      const save = async (positive, note) => {
        for (const id of ["rate-yes", "rate-no"]) $(id).disabled = true;
        const res = await self("PUT", runPath(id) + "/rating", { positive: positive, comment: $("rating-comment").value.trim() });
        for (const id of ["rate-yes", "rate-no"]) $(id).disabled = !may("run");
        if (view !== shown) return;
        if (res.ok) rating = res.data;
        mark();
        $("rating-note").textContent = res.ok ? note : res.error;
      };
      $("rating-comment").value = rating ? rating.comment || "" : "";
      $("rating-note").textContent = "The seller sees your rating and comment.";
      $("rate-yes").disabled = $("rate-no").disabled = !may("run");
      $("rate-yes").onclick = () => save(true, "Thank you. The seller sees your rating.");
      $("rate-no").onclick = () => save(false, "Thank you. Tell the seller what was wrong, if you like.");
      $("rating-form").onsubmit = (event) => {
        event.preventDefault();
        save(rating.positive, "Your comment is saved.");
      };
      mark();
      $("rating-section").hidden = !rating && !may("run");
    }

    async function drawApprovals() {
      const res = await self("GET", runPath(id) + "/approvals");
      if (view !== shown || !res.ok) return;
      const open = res.data.items.filter((a) => a.state === "pending");
      // Redrawing would take the button from under a click.
      const now = open.map((a) => a.id).join();
      if (now !== waiting) $("approvals").replaceChildren(...open.map((a) => approvalCard(id, a, refresh)));
      waiting = now;
      $("approvals-section").hidden = open.length === 0;
    }

    await refresh();
  }

  // --- one conversation -------------------------------------------------

  const messageStates = { queued: "Waiting", working: "Answering", failed: "No answer", cancelled: "Cancelled" };

  function messageItem(message) {
    const mine = message.role === "user";
    const notes = [when(message.created_at)];
    if (message.author) notes.unshift(message.author);
    if (mine && messageStates[message.state]) notes.push(messageStates[message.state]);
    if (message.error) notes.push(message.error.message);
    if (message.truncated) notes.push("Shortened");
    return el("li", { className: mine ? "user" : "agent" }, message.content || (mine ? "" : "The agent sent no text."),
      el("span", { className: "muted" }, notes.join(" · "), " ", !mine && message.run_id && !session.visitor ? el("a", { href: "#run=" + message.run_id, textContent: "Details" }) : null));
  }

  // personText says who answers, as far as a person has to do with it.
  function personText(person) {
    if (person.state === "waiting") return "Somebody was asked to join. Until they do, the agent goes on answering.";
    if (person.state === "joined") return person.name + " has joined and answers you now.";
    if (person.ended_by === "person" && person.name) return person.name + " has left. The agent answers again.";
    if (person.ended_by === "timeout") return "No person could answer in time. The agent answers again: send your last message again if you still need to.";
    return "";
  }

  async function showChat(id) {
    const view = ++shown;
    clearTimeout(timer);
    fail("");
    say($("chat-problem"), "");
    $("messages").replaceChildren();
    $("chat-approvals").replaceChildren();
    for (const part of ["composer", "chat-stop", "chat-delete", "chat-ask", "chat-agent", "chat-person"]) $(part).hidden = true;
    const drawn = new Map(); // the messages on the page, by seq
    const draft = el("li", { className: "agent" });
    const send = sender();
    let settled = 0; // every message up to here is final
    let seen = "";
    let waiting = "";
    let busy = false;
    let again = false;

    // One load at a time, as on a run's page.
    async function refresh() {
      if (view !== shown) return;
      again = true;
      if (busy) return;
      busy = true;
      try {
        while (again && view === shown) {
          again = false;
          clearTimeout(timer);
          await load();
        }
      } finally {
        busy = false;
      }
    }

    async function load() {
      const res = await self("GET", chatPath(id));
      if (view !== shown) return;
      if (!res.ok) {
        if (res.status === 404 && session && session.visitor) {
          // The day is over and the conversation gone.
          session = null;
          remember("");
          location.hash = "";
          startWidget();
          return;
        }
        fail(res.error);
        if (res.status !== 404) timer = setTimeout(refresh, pollMs * 3);
        return;
      }
      fail("");
      const chat = res.data;
      const working = chat.state === "working";
      $("chat-title").textContent = chat.title;
      const person = chat.person || {};
      const joined = person.state === "joined";
      const open = joined || person.state === "waiting";
      $("chat-state").textContent = working ? "Answering" : joined ? "With " + person.name : "Your turn";
      // A person's answers are free, also for somebody with no messages left.
      const full = chat.messages_left === 0 && !joined;
      $("chat-price").textContent = joined ? "Messages to " + person.name + " are free. " : typeof chat.messages_left === "number" ? "" : "Each message is one run. ";
      say($("chat-person"), personText(person));
      $("chat-ask").hidden = !may("run") || !chat.can_ask_person;
      $("chat-agent").hidden = !may("run") || !open;
      $("chat-agent").textContent = joined ? "Go on with the agent" : "No person needed";
      $("chat-delete").hidden = !may("run") || Boolean(session.visitor);
      $("composer").hidden = !may("run") || full;
      $("chat-stop").hidden = !may("run") || !working;
      $("chat-ends").textContent = "This conversation is deleted on " + when(chat.expires_at) + (full ? "." : " unless you write again.") +
        (typeof chat.messages_left === "number" && !joined ? (full ? (session.visitor ? " Sign in below to send more." : " It has no messages left: start another.") : " Messages left: " + chat.messages_left + ".") : "");
      show("chat");
      const now = [chat.messages, chat.state, chat.run_id, person.state].join();
      if (now !== seen && (await loadMessages())) seen = now;
      if (view !== shown) return;
      drawDraft(chat.draft);
      if (may("approve")) await drawApprovals(chat.run_id);
      if (view === shown && (working || now !== seen)) timer = setTimeout(refresh, pollMs / 2);
      else if (view === shown && open) timer = setTimeout(refresh, pollMs);
      else if (view === shown && chat.can_ask_person) timer = setTimeout(refresh, pollMs * 5); // a person may join unasked
    }

    async function loadMessages() {
      let after = settled;
      while (view === shown) {
        const res = await self("GET", chatPath(id) + "/messages?limit=100&after=" + after);
        if (view !== shown || !res.ok) return false;
        for (const message of res.data.items) {
          const node = messageItem(message);
          const old = drawn.get(message.seq);
          if (old) old.replaceWith(node);
          else $("messages").append(node);
          drawn.set(message.seq, node);
          const open = message.state === "queued" || message.state === "working";
          if (!open && message.seq === settled + 1) settled = message.seq;
        }
        if (!res.data.next_after) break;
        after = res.data.next_after;
      }
      return true;
    }

    function drawDraft(content) {
      draft.textContent = content || "";
      if (content) $("messages").append(draft);
      else draft.remove();
    }

    async function drawApprovals(run) {
      let open = [];
      if (run) {
        const res = await self("GET", runPath(run) + "/approvals");
        if (view !== shown || !res.ok) return;
        open = res.data.items.filter((a) => a.state === "pending");
      }
      // Redrawing would take the button from under a click.
      const now = open.map((a) => a.id).join();
      if (now === waiting) return;
      waiting = now;
      $("chat-approvals").replaceChildren(...(open.length ? [el("h3", { textContent: "Needs your decision" }),
        el("p", { className: "muted", textContent: "The agent wrote these requests. Read what it asks to do before you approve." })] : []), ...open.map((a) => approvalCard(run, a, refresh)));
    }

    $("composer").onsubmit = async (event) => {
      event.preventDefault();
      const body = { message: $("message").value };
      if (!body.message.trim()) return;
      say($("chat-problem"), "");
      const button = $("composer").querySelector("button[type=submit]");
      button.disabled = true;
      const res = await self("POST", chatPath(id) + "/messages", { ...body, dedupe_key: send.key(body) });
      button.disabled = false;
      if (view !== shown) return;
      if (!res.ok) {
        sayRefusal($("chat-problem"), res);
        if (res.data.code === "agent_visitor_sign_in") $("signup-email").focus();
        return;
      }
      send.done();
      $("message").value = "";
      refresh();
    };
    $("message").onkeydown = (event) => {
      if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) $("composer").requestSubmit();
    };
    const act = async (button, method, path, done, body) => {
      button.disabled = true;
      const res = await self(method, path, body);
      button.disabled = false;
      if (view !== shown) return;
      if (res.ok) done();
      else say($("chat-problem"), res.error);
    };
    $("chat-ask").onclick = () => act($("chat-ask"), "POST", chatPath(id) + "/person", refresh, {});
    $("chat-agent").onclick = () => act($("chat-agent"), "DELETE", chatPath(id) + "/person", refresh);
    $("chat-stop").onclick = () => act($("chat-stop"), "POST", chatPath(id) + "/stop", refresh);
    $("chat-delete").onclick = () => act($("chat-delete"), "DELETE", chatPath(id), () => (location.hash = ""));

    $("message").value = "";
    await refresh();
  }

  // --- the session ------------------------------------------------------

  function route() {
    if (takeLink()) return;
    if (!session) {
      showAgent();
      return;
    }
    if (session.visitor) {
      visit();
      return;
    }
    const at = new URLSearchParams(location.hash.slice(1));
    const run = at.get("run");
    const chat = at.get("chat");
    if (run || chat) say($("notice"), "");
    if (run) showRun(run);
    else if (chat) showChat(chat);
    else home();
  }

  function signedIn(data) {
    session = data;
    homeURL = data.home_url || "";
    look(data, widget ? "/widget/logo?key=" + encodeURIComponent(widgetKey) : "/self/logo");
    $("seller").textContent = data.seller_name && !data.visitor ? "Agents from " + data.seller_name : "Agents";
    $("customer").textContent = data.visitor ? data.seller_name || "Agents" : data.customer_name;
    document.title = data.visitor ? "Agents" : "Agents for " + data.customer_name;
    // The site signs out whom it signed in.
    $("sign-out").hidden = Boolean(data.visitor) || (widget && site.vouched);
    route();
  }

  // look puts on the seller's color and logo. Another seller's link can open
  // in the same tab.
  function look(data, logo) {
    accent(data.accent_color);
    $("logo").hidden = true;
    $("logo").onload = null;
    $("logo").removeAttribute("src");
    if (!data.has_logo) return;
    $("logo").onload = () => ($("logo").hidden = false);
    $("logo").src = base + logo;
  }

  // --- payment ------------------------------------------------------------

  function drawPayment() {
    $("payment-section").hidden = !payment;
    if (!payment) return;
    const card = payment.card;
    $("payment-text").textContent = freeOnly() ? "Your free runs need no card. " + paidWhen()
      : card ? "Paid runs are charged to your " + card.brand + " card ending in " + card.last4 + ", which expires " + card.exp_month + "/" + card.exp_year + "."
        : payment.standing === "approved" ? "The seller opened paid runs for you and bills you itself." : "You can start paid runs.";
    $("save-card").textContent = payment.standing === "card" ? "Change card" : "Save a card";
    $("save-card").hidden = !payment.can_save_card || !may("run");
  }

  async function saveCard() {
    say($("payment-problem"), "");
    $("save-card").disabled = true;
    const res = await self("POST", "/payment");
    $("save-card").disabled = false;
    if (!res.ok) {
      say($("payment-problem"), res.error);
      return;
    }
    const to = new URL(res.data.url);
    if (to.protocol === "https:") location.assign(to.href);
  }

  // takeCheckout finishes a card Stripe's page saved, which the address says
  // when the browser comes back.
  async function takeCheckout() {
    const at = new URLSearchParams(location.search);
    const checkout = at.get("checkout");
    if (!checkout) return;
    at.delete("checkout");
    history.replaceState(null, "", location.pathname + (at.size ? "?" + at : "") + location.hash);
    if (checkout === "cancelled") {
      say($("notice"), "No card was saved.");
      return;
    }
    const res = await self("POST", "/payment/complete", { checkout: checkout });
    say($("notice"), res.ok ? "Your card is saved. You can start paid runs now." : res.error);
  }

  // --- the public page ----------------------------------------------------

  const sellerQuery = () => (seller ? "?seller=" + encodeURIComponent(seller) : "");

  // publicPage shows what strangers see: the agents and a way in. It returns
  // false where there is no such page.
  async function publicPage() {
    const view = ++shown;
    clearTimeout(timer);
    const res = await call("GET", widget ? "/widget/public?key=" + encodeURIComponent(widgetKey) : "/public" + sellerQuery());
    if (view !== shown) return true;
    if (res.status === 404 && !seller && !widget) return false;
    if (!res.ok) {
      gate(res.status === 404 ? "There is no page here" : "This page could not be loaded", res.error);
      return true;
    }
    const page = res.data;
    look(page, widget ? "/widget/logo?key=" + encodeURIComponent(widgetKey) : "/public/logo" + sellerQuery());
    $("seller").textContent = "Agents";
    $("customer").textContent = page.seller_name || "Agents";
    document.title = page.seller_name ? "Agents from " + page.seller_name : "Agents";
    $("sign-out").hidden = true;
    $("signup-text").textContent = page.signups_open ? "We email you a link. There is no password and no card to start."
      : "New customers cannot sign up now. If you already are one, sign in with your email.";
    const account = page.auth_url ? outside(page.auth_url, page.seller_name ? "Sign in with your " + page.seller_name + " account" : "Sign in with your account") : null;
    $("signup-auth").replaceChildren(...(account ? ["Or: ", account] : []));
    $("signup-auth").hidden = !account;
    if (widget) drawSignIn(page);
    $("public-list").hidden = !page.signups_open;
    const agents = page.agents.filter(wanted);
    $("public-agents").replaceChildren(...(agents.length ? agents.map((agent) => publicCard(agent, page))
      : [el("p", { className: "card muted", textContent: "There are no agents here yet." })]));
    show("public");
    showAgent();
    return true;
  }

  // wanted: the site may show one agent only.
  const wanted = (agent) => !site || !site.agent || agent.agent === site.agent;

  function publicCard(agent, page) {
    const lines = priceLines(agent.pricing);
    if (agent.chat && agent.chat_pricing === "conversation") lines[0] = chatPrice(agent);
    if (agent.trial_runs) lines.unshift(agent.trial_runs === 1 ? "First run free" : "First " + agent.trial_runs + " runs free");
    if (agent.model_key === "customer") lines.push("Runs on your own model key");
    if ((agent.connections || []).length) lines.push("Works on your " + agent.connections.map((id) => names[id] || id).join(" and ") + " account");
    if (agent.files !== "none") lines.push(agent.files === "required" ? "Needs files from you" : "Takes files");
    if (agent.rating) lines.unshift(agent.rating.positive_percent + "% of " + agent.rating.customers + " charged customers were happy");
    const title = widget ? el("h3", { textContent: agent.title }) : el("h3", {}, el("a", { href: "#agent=" + encodeURIComponent(agent.agent), textContent: agent.title }));
    const card = el("section", { className: "card" }, title,
      agent.description ? el("p", { className: "text", textContent: agent.description }) : null, el("p", { className: "muted", textContent: lines.join(" · ") }),
      widget && page.visitor_messages && page.visitor_agents.includes(agent.agent) ? visitorForm(agent, page.visitor_messages) : null);
    card.dataset.agent = agent.agent;
    return card;
  }

  // showAgent marks the agent a direct link names.
  function showAgent() {
    const name = new URLSearchParams(location.hash.slice(1)).get("agent");
    for (const card of $("public-agents").children) {
      const named = Boolean(name) && card.dataset.agent === name;
      card.classList.toggle("named", named);
      if (named) card.scrollIntoView({ block: "nearest" });
    }
  }

  async function askLink(event) {
    event.preventDefault();
    say($("signup-problem"), "");
    say($("signup-sent"), "");
    const button = $("signup").querySelector("button");
    button.disabled = true;
    const body = { email: $("signup-email").value.trim() };
    if (seller) body.seller = seller;
    const res = widget ? await call("POST", "/widget/signup", { key: widgetKey, email: body.email, page_url: site.page }) : await call("POST", "/signup", body);
    button.disabled = false;
    say(res.ok ? $("signup-sent") : $("signup-problem"), res.ok ? res.data.message : res.error);
  }

  // signInAgain opens the seller's public page, which is this page or the same
  // page on the seller's own domain.
  function signInAgain(url) {
    const to = new URL(url);
    if (to.protocol === "https:") location.assign(to.href);
  }

  // signupAuth trades what the seller's sign-in page sent back for a link.
  async function signupAuth(token) {
    gate("Signing you in", "One moment.");
    const body = { access_token: token };
    if (seller) body.seller = seller;
    const res = await call("POST", "/signup/auth", body);
    if (res.ok) await signupLink(res.data.link);
    else gate("You are not signed in", res.error, "Try again", () => publicPage());
  }

  // signupLink names who the link signs in before anything is used up.
  // spent forgets the widget's emailed link once it was used or refused. After
  // a failure that passes, the same link works.
  function spent(res) {
    if (site && (res.ok || (res.status >= 400 && res.status < 500 && res.status !== 429))) site.signup = "";
  }

  async function signupLink(secret) {
    gate("Opening your link", "One moment.");
    const res = await call("POST", "/signup/link", { link: secret });
    if (!res.ok) {
      spent(res);
      gate(res.status === 409 ? "This link does not work" : "This page could not be loaded", res.error, widget ? "Go on" : "", widget ? startWidget : null);
      return;
    }
    const from = res.data.seller_name ? " from " + res.data.seller_name : "";
    gate("Agents" + from, (res.data.new_customer ? "Sign up as " : "Sign in as ") + res.data.email + ". Continue only if you asked for this link.",
      res.data.new_customer ? "Sign up" : "Sign in", () => open({ signup: secret }));
  }

  // accent colors the buttons, with text that stays readable on it.
  function accent(color) {
    document.documentElement.style.removeProperty("--accent");
    document.documentElement.style.removeProperty("--on-accent");
    if (!/^#[0-9a-f]{6}$/.test(color || "")) return;
    const [r, g, b] = [1, 3, 5].map((i) => {
      const c = parseInt(color.slice(i, i + 2), 16) / 255;
      return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    const light = 0.2126 * r + 0.7152 * g + 0.0722 * b;
    document.documentElement.style.setProperty("--accent", color);
    document.documentElement.style.setProperty("--on-accent", light > 0.179 ? "#000" : "#fff");
  }

  // takeLink moves a link's secret out of the address bar and history. What
  // the link does waits for the button: mail scanners open links too.
  function takeLink() {
    const found = new URLSearchParams(location.hash.slice(1));
    const link = found.get("link");
    const confirm = found.get("confirm");
    const stop = found.get("stop");
    const signup = found.get("signup");
    const token = found.get("access_token");
    if (!link && !confirm && !stop && !signup && !token) return false;
    history.replaceState(null, "", location.pathname + (token ? location.search : ""));
    fail("");
    if (token) {
      session = null;
      signupAuth(token);
      return true;
    }
    if (signup) {
      session = null;
      signupLink(signup);
    } else if (link) {
      session = null;
      gate("Open your agents", "This link works once. Continue only if you got it from the business that sells you these agents.", "Open your agents", () => open({ link: link }));
    } else if (confirm) {
      gate("Confirm your email", "You will get an email here when a run finishes. Every email has a link to stop them.", "Confirm", () => emailLink({ confirm: confirm }, "Your email is confirmed"));
    } else {
      gate("Stop the emails", "You will get no more emails when runs finish. The runs themselves go on.", "Stop the emails", () => emailLink({ stop: stop }, "The emails are stopped"));
    }
    return true;
  }

  async function open(link) {
    const turn = site && site.turn;
    const res = widget ? await openWidget(link) : await call("POST", "/session", link);
    if (link.signup) spent(res);
    if (site && turn !== site.turn) return; // the site says somebody else is there now
    if (res.ok) signedIn(res.data);
    else if (widget) gate("This link does not work", res.error, "Go on", startWidget);
    else if (res.status === 401 || res.status === 409) gate("This link is no longer valid", res.error);
    else fail(res.error);
  }

  async function emailLink(body, title) {
    const res = await call("POST", "/email", body);
    if (res.ok) gate(title, "You can close this page.");
    else if (res.status === 409) gate("This link is no longer valid", res.error);
    else fail(res.error);
  }

  // takeConnection reads how a sign-in at a provider ended, which the
  // address says when the browser comes back.
  function takeConnection() {
    const state = new URLSearchParams(location.search).get("connection_state");
    if (!state) return;
    history.replaceState(null, "", location.pathname + location.hash);
    say($("notice"), state === "active" || state === "refreshing" ? "Your account is connected."
      : state === "pending" ? "Your account is being connected. Reload the page in a moment." : "Your account was not connected. You can try again below.");
  }

  // --- the widget -------------------------------------------------------

  // One site's pages, or two of its subdomains, may show two sellers' widgets.
  const tokenKey = "gregale-agents-session:" + widgetKey;

  // remember keeps a session for the next page. Browsers give each site its
  // own copy of a frame's storage, or none.
  function remember(secret) {
    token = secret;
    try {
      if (secret) localStorage.setItem(tokenKey, secret);
      else localStorage.removeItem(tokenKey);
    } catch (e) {
      // It lasts as long as the page.
    }
  }

  function remembered() {
    try {
      return localStorage.getItem(tokenKey) || "";
    } catch (e) {
      return "";
    }
  }

  // openWidget starts a session for whoever the body names. One the site
  // vouched for is not kept: the site says again who it is on the next page.
  async function openWidget(body) {
    token = "";
    const turn = site.turn;
    const res = await call("POST", "/widget/session", { key: widgetKey, site: site.origin, ...body });
    if (turn !== site.turn) return res;
    site.vouched = res.ok && Boolean(body.link);
    if (res.ok && site.vouched) token = res.data.token;
    else if (res.ok) remember(res.data.token);
    return res;
  }

  // openFull opens the full page in a new tab. The tab opens with the click,
  // because a browser refuses one that comes later.
  async function openFull(problem) {
    const tab = window.open("", "_blank");
    const res = await call("POST", "/widget/page-link", {});
    if (res.ok && tab) {
      tab.opener = null;
      tab.location.replace(res.data.url);
      return;
    }
    if (tab) tab.close();
    say(problem, res.ok ? "Your browser stopped the new tab. " : res.error);
    const link = res.ok ? outside(res.data.url, "Open the full page", true) : null;
    if (link) problem.append(link);
  }

  let signInDrawn = false;

  function drawSignIn(page) {
    signInDrawn = true;
    $("signup").hidden = !page.email_sign_in;
    $("signup-section").querySelector("h2").textContent = page.email_sign_in ? "Sign up or sign in" : "Sign in";
    if (!page.email_sign_in) $("signup-text").textContent = "Sign in on this site to use these agents.";
  }

  // visit shows a visitor its conversation, above the way to sign in.
  async function visit() {
    const id = session.conversation_id;
    if (!id || !signInDrawn) await publicPage();
    if (id && session && session.conversation_id === id) showChat(id);
  }

  // visitorForm asks an agent something before signing in.
  function visitorForm(agent, most) {
    const message = el("textarea", { id: "visitor-" + agent.agent, required: true, maxLength: 4000 });
    const problem = alertLine();
    const button = el("button", { type: "submit", textContent: "Send" });
    const form = el("form", {}, el("label", { htmlFor: message.id, textContent: "Ask now" }), message,
      el("p", { className: "muted", textContent: (most === 1 ? "One message" : "Up to " + most + " messages") + " before you sign in. The conversation is deleted a day later." }), problem, button);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      say(problem, "");
      button.disabled = true;
      const visit = session && session.visitor ? { ok: true, data: session } : await openWidget({ visitor: true });
      if (visit.ok) session = visit.data;
      const res = visit.ok ? await self("POST", agentPath(agent, "conversations"), { inputs: {}, message: message.value }) : visit;
      button.disabled = false;
      if (!res.ok) {
        say(problem, res.error);
        return;
      }
      session.conversation_id = res.data.id;
      signedIn(session);
    });
    return form;
  }

  // vouch asks the site for a link of whoever is signed in there.
  function vouch() {
    return new Promise((resolve) => {
      const id = crypto.randomUUID();
      const done = (link) => {
        clearTimeout(late);
        site.port.removeEventListener("message", hear);
        resolve(link);
      };
      const hear = ({ data }) => {
        if (data && data.id === id) done(typeof data.result === "string" ? data.result : "");
      };
      const late = setTimeout(() => done(""), 15000);
      site.port.addEventListener("message", hear);
      site.port.postMessage({ id: id, type: "user" });
    });
  }

  const linkSecret = (link) => new URLSearchParams(link.slice(link.indexOf("#") + 1)).get("link") || "";

  // startWidget finds out who is there: an emailed link, the site's own
  // customer, somebody from an earlier page, or a stranger.
  async function startWidget() {
    const turn = ++site.turn;
    session = null;
    token = "";
    if (site.signup) {
      await signupLink(site.signup);
      return;
    }
    if (site.hasUser) {
      gate("Signing you in", "One moment.");
      const secret = linkSecret(await vouch());
      if (turn !== site.turn) return;
      if (secret) {
        await open({ link: secret });
        return;
      }
    }
    token = remembered();
    if (token) {
      const res = await call("GET", "/widget/session");
      if (turn !== site.turn) return;
      if (res.ok) {
        site.vouched = false;
        signedIn(res.data);
        return;
      }
      if (res.status === 401) remember("");
    }
    $("sign-out").hidden = true;
    await publicPage();
  }

  // hearSite takes the channel the site's script sends, once. The browser says
  // which origin it came from.
  function hearSite() {
    gate("Loading", "One moment.");
    window.addEventListener("message", (event) => {
      if (site || event.source !== window.parent || !event.data || event.data.type !== "gregale-agents" || !event.ports[0]) return;
      site = { port: event.ports[0], origin: event.origin, turn: 0, vouched: false };
      site.port.addEventListener("message", ({ data }) => {
        if (!data || typeof data.page !== "string") return;
        Object.assign(site, { page: data.page, agent: data.agent, hasUser: data.hasUser === true });
        // An emailed link waits for its button, whatever the site says later.
        if (site.signup && !data.signup) return;
        site.signup = data.signup || "";
        startWidget();
      });
      site.port.start();
    });
  }

  async function signOut() {
    if (widget) {
      const res = await call("DELETE", "/widget/session");
      if (!res.ok && res.status !== 401) {
        fail(res.error);
        return;
      }
      remember("");
      history.replaceState(null, "", location.pathname + location.search);
      await startWidget();
      return;
    }
    const res = await call("DELETE", "/session");
    if (!res.ok && res.status !== 401) {
      fail(res.error);
      return;
    }
    const again = session && session.public;
    session = null;
    history.replaceState(null, "", location.pathname);
    if (again) gate("You are signed out", "Sign in again with a link to your email.", "Sign in", () => signInAgain(again));
    else gate("You are signed out", "Ask for a new link to come back.");
  }

  async function start() {
    $("open").addEventListener("click", async () => {
      $("open").disabled = true;
      await gateAct();
      $("open").disabled = false;
    });
    $("sign-out").addEventListener("click", signOut);
    $("signup").addEventListener("submit", askLink);
    $("save-card").addEventListener("click", saveCard);
    window.addEventListener("hashchange", route);
    $("open-full").addEventListener("click", () => openFull($("full-problem")));
    if (widget) {
      hearSite();
      return;
    }
    takeConnection();
    if (takeLink()) return;
    const res = await call("GET", "/session");
    // A session of another seller's customer must not hide this seller's page.
    if (res.ok && seller && res.data.seller !== seller && (await publicPage())) return;
    if (res.ok) {
      session = res.data; // finishing a card is a write of this session
      await takeCheckout();
      if (session) signedIn(res.data);
    } else if (res.status === 401 && (await publicPage())) return;
    else if (res.status === 401) gate("Open the link you were sent", "This page opens from a link. Ask for a new one if yours has expired.");
    else gate("This page could not be loaded", res.error);
  }

  start();
})();

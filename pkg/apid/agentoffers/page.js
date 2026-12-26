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
    for (const view of ["gate", "home", "run"]) $(view).hidden = view !== id;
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
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET" && session) headers["X-Gregale-CSRF"] = session.csrf_token;
    let res;
    try {
      res = await fetch(base + path, { method: method, headers: headers, body: body === undefined ? undefined : JSON.stringify(body),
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
      session = null;
      gate("Your session has ended", "Ask for a new link where you got the last one.");
    }
    return { ok: res.ok, status: res.status, data: data, error: res.ok ? "" : data.detail || "Something went wrong. Try again." };
  }

  const self = (method, path, body) => call(method, "/self" + path, body);
  const may = (what) => session !== null && session.scopes.includes("platform_tenant:agents:" + what);
  const runPath = (id) => "/agent-runs/" + encodeURIComponent(id);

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

  function startForm(agent, index) {
    const schema = agent.input_schema || {};
    const properties = Object.entries(schema.properties || {}).filter(([, p]) => p && typeof p === "object");
    const required = Array.isArray(schema.required) ? schema.required : [];
    const id = (i) => "agent-" + index + "-" + i;
    // A schema that lists no properties still takes an object: ask for it.
    const whole = properties.length ? null : field(id(0), "Input", { type: "object" }, false);
    const fields = properties.map(([name, p], i) => [name, field(id(i), name, p, required.includes(name))]);
    const problem = el("p", { className: "error", hidden: true });
    problem.setAttribute("role", "alert");
    const button = el("button", { type: "submit", textContent: "Start run" });
    const plan = planFields("agent-" + index, (now) => (button.textContent = now ? "Start run" : "Save schedule"));
    const form = el("form", {}, ...(whole ? [whole.node] : fields.map(([, f]) => f.node)), plan.node, problem, button);
    // The same key goes with every retry of one submission, so a lost
    // answer cannot start, and charge for, a second run.
    let key = "";
    let sent = "";
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      problem.hidden = true;
      let inputs;
      try {
        inputs = whole ? whole.read() || {} : Object.fromEntries(fields.map(([name, f]) => [name, f.read()]).filter(([, v]) => v !== undefined));
      } catch (e) {
        problem.textContent = e.message;
        problem.hidden = false;
        return;
      }
      const schedule = plan.read();
      if (schedule) {
        button.disabled = true;
        const res = await self("POST", "/agents/" + encodeURIComponent(agent.agent) + "/schedules", { schedule: schedule, timezone: timezone(), inputs: inputs });
        button.disabled = false;
        if (res.ok) {
          details.open = false;
          await loadSchedules();
          $("schedules-section").scrollIntoView({ block: "nearest" });
        } else say(problem, res.error);
        return;
      }
      const body = JSON.stringify(inputs);
      if (!key || body !== sent) key = crypto.randomUUID();
      sent = body;
      button.disabled = true;
      const res = await self("POST", "/agents/" + encodeURIComponent(agent.agent) + "/runs", { inputs: inputs, dedupe_key: key });
      button.disabled = false;
      if (res.ok) {
        key = "";
        location.hash = "run=" + res.data.id;
        return;
      }
      problem.textContent = res.error;
      const upgrade = outside(res.data.upgrade_url, "See other plans", true);
      if (upgrade) problem.append(" ", upgrade);
      problem.hidden = false;
    });
    const details = el("details", {}, el("summary", { textContent: "Start or schedule a run" }), form);
    return details;
  }

  // --- schedules --------------------------------------------------------

  const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
  const timezone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

  // planFields asks when to run. read returns a cron expression, empty for
  // a run now.
  function planFields(id, changed) {
    const often = el("select", { id: id + "-when" }, ...[["now", "Now"], ["hour", "Every hour"], ["day", "Every day"], ["week", "Every week"], ["month", "Every month"]]
      .map(([value, label]) => el("option", { value: value, textContent: label })));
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
      node: el("fieldset", {}, part(often, "When"), parts.day, parts.date, parts.time),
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

  // --- home -------------------------------------------------------------

  function priceLines(pricing) {
    if (pricing.model !== "usage") return [money(pricing.price_millicents || 0) + " per successful run"];
    const most = typeof pricing.max_run_millicents === "number" ? "Priced by use, at most " + money(pricing.max_run_millicents) + " a run" : "Priced by use";
    return [most, pricing.charge_failed_runs ? "Runs that fail or are cancelled are charged for what they used" : "Only successful runs are charged"];
  }

  function agentCard(agent, index) {
    const lines = priceLines(agent.pricing);
    if (agent.trial_runs_left) lines.unshift(agent.trial_runs_left === 1 ? "Your next run is free" : "Your next " + agent.trial_runs_left + " runs are free");
    if (agent.included_runs_per_month) lines.push(agent.included_runs_used + " of " + agent.included_runs_per_month + " included runs used this month");
    if (typeof agent.max_runs_per_day === "number") lines.push("Up to " + agent.max_runs_per_day + " runs a day");
    if (typeof agent.max_concurrent === "number") lines.push("Up to " + agent.max_concurrent + " at once");
    if (agent.model_key === "customer") lines.push("Runs on your own model key");
    return el("section", { className: "card" }, el("h3", { textContent: agent.title }),
      agent.description ? el("p", { className: "text", textContent: agent.description }) : null,
      el("p", { className: "muted", textContent: lines.join(" · ") }),
      (agent.needs_connections || []).length ? el("p", { textContent: "Connect your " + agent.needs_connections.map((id) => names[id] || id).join(" and ") + " account above to use this agent." })
        : agent.can_start && may("run") ? startForm(agent, index) : null);
  }

  function runRow(run) {
    const badge = el("span");
    stateBadge(badge, run);
    return el("li", {}, el("div", { className: "row" }, el("a", { href: "#run=" + run.id, textContent: run.title || run.agent }), badge),
      el("span", { className: "muted", textContent: [when(run.queued_at), run.scheduled ? "Scheduled" : "", cost(run)].filter(Boolean).join(" · ") }));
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
    const [agents, usage] = await Promise.all([self("GET", "/agents"), self("GET", "/agent-usage")]);
    if (view !== shown) return;
    if (!agents.ok || !usage.ok) {
      fail(agents.error || usage.error);
      return;
    }
    drawUsage(usage.data);
    const cards = agents.data.items.map(agentCard);
    $("agents").replaceChildren(...(cards.length ? cards : [el("p", { className: "card muted", textContent: "Your plan has no agents." })]));
    show("home");
    loadRuns("");
    loadConnections();
    loadSchedules();
    if (may("run")) loadEmail();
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
      el("a", { href: base + "/self" + runPath(id) + "/outputs/files/" + file.name.split("/").map(encodeURIComponent).join("/"),
        download: file.name.split("/").pop(), textContent: file.name }),
      " ", el("span", { className: "muted", textContent: file.size.toLocaleString() + " bytes" }))));
    $("result-section").hidden = false;
    return true;
  }

  async function showRun(id) {
    const view = ++shown;
    clearTimeout(timer);
    fail("");
    $("events").replaceChildren();
    $("approvals").replaceChildren();
    for (const part of ["result-section", "approvals-section", "inputs-section", "cancel"]) $(part).hidden = true;
    let after = 0;
    let waiting = "";
    let drawn = false;
    let busy = false;
    let again = false;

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
        run.finished_at && ["Finished", when(run.finished_at)], cost(run) && ["Charge", cost(run)]]);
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
      $("inputs-section").hidden = !run.inputs;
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

  // --- the session ------------------------------------------------------

  function route() {
    if (takeLink()) return;
    if (!session) return;
    const run = new URLSearchParams(location.hash.slice(1)).get("run");
    if (run) say($("notice"), "");
    if (run) showRun(run);
    else home();
  }

  function signedIn(data) {
    session = data;
    homeURL = data.home_url || "";
    accent(data.accent_color);
    // Another seller's link can open in the same tab.
    $("logo").hidden = true;
    $("logo").onload = null;
    $("logo").removeAttribute("src");
    if (data.has_logo) {
      $("logo").onload = () => ($("logo").hidden = false);
      $("logo").src = base + "/self/logo";
    }
    $("seller").textContent = data.seller_name ? "Agents from " + data.seller_name : "Agents";
    $("customer").textContent = data.customer_name;
    document.title = "Agents for " + data.customer_name;
    $("sign-out").hidden = false;
    route();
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
    if (!link && !confirm && !stop) return false;
    history.replaceState(null, "", location.pathname);
    fail("");
    if (link) {
      session = null;
      gate("Open your agents", "This link works once. Continue only if you got it from the business that sells you these agents.", "Open your agents", () => open(link));
    } else if (confirm) {
      gate("Confirm your email", "You will get an email here when a run finishes. Every email has a link to stop them.", "Confirm", () => emailLink({ confirm: confirm }, "Your email is confirmed"));
    } else {
      gate("Stop the emails", "You will get no more emails when runs finish. The runs themselves go on.", "Stop the emails", () => emailLink({ stop: stop }, "The emails are stopped"));
    }
    return true;
  }

  async function open(link) {
    const res = await call("POST", "/session", { link: link });
    if (res.ok) signedIn(res.data);
    else if (res.status === 401) gate("This link is no longer valid", res.error);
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

  async function signOut() {
    const res = await call("DELETE", "/session");
    if (!res.ok && res.status !== 401) {
      fail(res.error);
      return;
    }
    session = null;
    history.replaceState(null, "", location.pathname);
    gate("You are signed out", "Ask for a new link to come back.");
  }

  async function start() {
    $("open").addEventListener("click", async () => {
      $("open").disabled = true;
      await gateAct();
      $("open").disabled = false;
    });
    $("sign-out").addEventListener("click", signOut);
    window.addEventListener("hashchange", route);
    takeConnection();
    if (takeLink()) return;
    const res = await call("GET", "/session");
    if (res.ok) signedIn(res.data);
    else if (res.status === 401) gate("Open the link you were sent", "This page opens from a link. Ask for a new one if yours has expired.");
    else gate("This page could not be loaded", res.error);
  }

  start();
})();

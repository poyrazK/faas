// Adds the agent to a website:
//   <script src="https://<your-app>/agent.js" data-label="Ask us" defer></script>
// It adds a button that opens the chat in a frame, so the chat and your page
// cannot read each other. Your page can give the agent tools and say who is
// signed in. This works before and after the script has loaded:
//   (window.gregaleAgent ||= []).push((agent) => {
//     agent.tool("add_to_cart", { description: "...", input: { sku: "The product's SKU" } }, ({ sku }) => cart.add(sku));
//     agent.user(() => fetch("/agent-token").then((r) => r.text()));
//   });
(() => {
  const script = document.currentScript;
  const queued = window.gregaleAgent;
  if (!script || queued?.tool) return;
  const origin = new URL(script.src).origin;
  const label = script.dataset.label || "Chat";
  const color = script.dataset.color || "#1f6feb";
  const openKey = "gregale-web-agent-open";
  const tools = new Map();
  let userSource = null;
  let token = null;
  let port = null;
  let setOpen = null;
  let news = () => {};
  let wantOpen = wasOpen();
  let host = null;
  let shown = true;

  // An open chat opens again on the next page, so a tool may lead there.
  function wasOpen() {
    try {
      return sessionStorage.getItem(openKey) === "1";
    } catch {
      return false;
    }
  }

  function rememberOpen(open) {
    try {
      if (open) sessionStorage.setItem(openKey, "1");
      else sessionStorage.removeItem(openKey);
    } catch {}
  }

  // tell describes the page to the chat. The functions stay here.
  const tell = () => port?.postMessage({ tools: [...tools.values()].map(({ run, ...about }) => about), hasUser: userSource != null });

  const agent = {
    // tool lets the agent call fn(input) in this page and returns a function
    // that takes the tool away. The visitor approves each call, unless
    // readOnly says it changes nothing. input maps each field to its
    // description or JSON Schema; input_schema replaces it when you need more.
    tool(name, { description, title, input = {}, input_schema, readOnly = false } = {}, fn) {
      if (!/^[a-zA-Z0-9_-]{1,64}$/.test(name)) throw new Error(`gregaleAgent: the tool name ${JSON.stringify(name)} may have up to 64 letters, digits, _ and -`);
      if (typeof description !== "string" || !description.trim()) throw new Error(`gregaleAgent: tool ${name} needs a description`);
      if (typeof fn !== "function") throw new Error(`gregaleAgent: tool ${name} needs a function`);
      const properties = Object.fromEntries(Object.entries(input).map(([key, v]) => [key, typeof v === "string" ? { type: "string", description: v } : v]));
      const schema = input_schema ?? { type: "object", properties, required: Object.keys(properties), additionalProperties: false };
      const tool = { name, description, title: title || name.replace(/[_-]+/g, " "), readOnly: readOnly === true, input_schema: JSON.parse(JSON.stringify(schema)), run: fn };
      tools.set(name, tool);
      tell();
      return () => {
        if (tools.get(name) !== tool) return;
        tools.delete(name);
        tell();
      };
    },
    // user says who is signed in: a token from your backend, or a function
    // that returns one. Call it again when that changes; null signs out.
    user(source) {
      userSource = source || null;
      token = null;
      tell();
    },
    open: () => (setOpen ? setOpen(true) : (wantOpen = true)),
    close: () => (setOpen ? setOpen(false) : (wantOpen = false)),
    // show(false) takes the button and the chat off a page that has no use for
    // them; the chat goes on when they are back.
    show(visible) {
      shown = visible;
      if (host) host.style.display = shown ? "" : "none";
    },
    push(...fns) {
      for (const fn of fns) {
        try {
          fn(agent);
        } catch (err) {
          console.error(err);
        }
      }
    },
  };
  window.gregaleAgent = agent;
  if (Array.isArray(queued)) agent.push(...queued);

  async function userToken() {
    if (token && expiry(token) - Date.now() > 60_000) return token;
    const source = userSource;
    const next = (typeof source === "function" ? await source() : source) || null;
    if (source === userSource) token = next;
    return next;
  }

  function expiry(jwt) {
    try {
      return JSON.parse(atob(jwt.split(".")[1].replace(/-/g, "+").replace(/_/g, "/"))).exp * 1000 || 0;
    } catch {
      return 0;
    }
  }

  async function answer(call) {
    if (call.type === "user") return userToken();
    const tool = tools.get(call.name);
    if (!tool) throw new Error("This page does not have that tool.");
    const out = await tool.run(call.input);
    return typeof out === "string" ? out : JSON.stringify(out ?? "Done.");
  }

  // connect gives the chat its own channel to this page. Only a document from
  // the agent's origin can receive it.
  function connect(frame) {
    const channel = new MessageChannel();
    port = channel.port1;
    port.onmessage = async ({ data }) => {
      if (data.type === "news") return news();
      const reply = channel.port1;
      try {
        reply.postMessage({ id: data.id, result: await answer(data) });
      } catch (err) {
        console.error("gregaleAgent:", data.name ?? data.type, err);
        reply.postMessage({ id: data.id, error: String(err?.message ?? err).slice(0, 500) });
      }
    };
    frame.contentWindow.postMessage({ type: "gregale-agent" }, origin, [channel.port2]);
    tell();
  }

  const mount = () => {
    host = document.createElement("div");
    agent.show(shown);
    host.id = "gregale-web-agent";
    const root = host.attachShadow({ mode: "closed" });
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = label;
    button.setAttribute("aria-expanded", "false");
    button.style.cssText = "position:fixed;right:20px;bottom:20px;z-index:2147483647;border:0;border-radius:24px;padding:12px 20px;font:600 15px system-ui,sans-serif;color:#fff;cursor:pointer;box-shadow:0 2px 12px #0004";
    button.style.background = color;
    let frame = null;
    let isOpen = false;
    setOpen = (open) => {
      if (open === isOpen) return;
      isOpen = open;
      if (!frame) {
        // Loaded when first opened, so the agent stays parked until someone
        // wants to talk to it.
        frame = document.createElement("iframe");
        frame.src = `${origin}/`;
        frame.title = label;
        frame.style.cssText = "position:fixed;right:20px;bottom:80px;z-index:2147483647;width:min(380px,calc(100vw - 40px));height:min(560px,calc(100vh - 100px));border:0;border-radius:12px;box-shadow:0 4px 24px #0005;background:Canvas";
        frame.addEventListener("load", () => connect(frame));
        root.append(frame);
      }
      frame.style.display = open ? "block" : "none";
      button.textContent = open ? "Close" : label;
      button.setAttribute("aria-expanded", String(open));
      rememberOpen(open);
    };
    button.addEventListener("click", () => setOpen(!isOpen));
    // Someone from the team wrote while the chat was closed.
    news = () => {
      if (!isOpen) button.textContent = `${label} •`;
    };
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") setOpen(false);
    });
    root.append(button);
    document.body.append(host);
    if (wantOpen) setOpen(true);
  };
  if (document.body) mount();
  else document.addEventListener("DOMContentLoaded", mount);
})();

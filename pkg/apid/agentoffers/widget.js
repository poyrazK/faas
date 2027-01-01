// Puts the agents a business sells on its own site (ADR-20261231165000):
//   <script src="https://…/v1/customer-agents/widget.js" data-widget="wgt_…" defer></script>
// data-agent shows one agent only; data-label and data-color change the button.
// The agents open in a frame, so they and the site cannot read each other. The
// site can say who is signed in, before or after this script has loaded:
//   (window.gregaleAgents ||= []).push((agents) => {
//     agents.user(() => fetch("/agents-link").then((r) => r.text()));
//   });
(() => {
  const script = document.currentScript;
  const queued = window.gregaleAgents;
  if (!script || (queued && queued.user)) return;
  const origin = new URL(script.src).origin;
  const key = script.dataset.widget || "";
  const label = script.dataset.label || "Agents";
  const color = script.dataset.color || "#1f6feb";
  const openKey = "gregale-agents-open";
  let userSource = null;
  let port = null;
  let setOpen = null;
  let signup = takeSignup();
  let wantOpen = Boolean(signup) || wasOpen();

  // takeSignup takes an emailed link's secret out of the address bar.
  function takeSignup() {
    const found = new URLSearchParams(location.hash.slice(1)).get("gregale-agents");
    if (found) history.replaceState(history.state, "", location.pathname + location.search);
    return found || "";
  }

  function wasOpen() {
    try {
      return sessionStorage.getItem(openKey) === "1";
    } catch (e) {
      return false;
    }
  }

  function rememberOpen(open) {
    try {
      if (open) sessionStorage.setItem(openKey, "1");
      else sessionStorage.removeItem(openKey);
    } catch (e) {
      // The widget starts closed on the next page.
    }
  }

  const tell = () => {
    if (!port) return;
    port.postMessage({ page: location.origin + location.pathname, agent: script.dataset.agent || "", hasUser: userSource !== null, signup: signup });
    signup = "";
  };

  const agents = {
    // user says who is signed in: a function that returns a link your backend
    // made for that customer, which works once. Call it again when somebody
    // else signs in; null signs out.
    user(source) {
      userSource = source || null;
      tell();
    },
    open: () => (setOpen ? setOpen(true) : (wantOpen = true)),
    close: () => (setOpen ? setOpen(false) : (wantOpen = false)),
    push(...fns) {
      for (const fn of fns) {
        try {
          fn(agents);
        } catch (err) {
          console.error("gregaleAgents:", err);
        }
      }
    },
  };
  window.gregaleAgents = agents;
  if (Array.isArray(queued)) agents.push(...queued);

  // connect gives the frame its own channel to this page. Only a document of
  // the agents' origin can receive it.
  function connect(frame) {
    const channel = new MessageChannel();
    port = channel.port1;
    port.onmessage = async ({ data }) => {
      const answer = { id: data.id, result: null };
      try {
        const link = typeof userSource === "function" ? await userSource() : userSource;
        if (typeof link === "string") answer.result = link.trim();
      } catch (err) {
        console.error("gregaleAgents: the site did not say who is signed in:", err);
      }
      channel.port1.postMessage(answer);
    };
    frame.contentWindow.postMessage({ type: "gregale-agents" }, origin, [channel.port2]);
    tell();
  }

  const mount = () => {
    const host = document.createElement("div");
    host.id = "gregale-agents";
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
        // Loaded when first opened, so a page nobody uses it on costs nothing.
        frame = document.createElement("iframe");
        frame.src = origin + "/v1/customer-agents/widget?key=" + encodeURIComponent(key);
        frame.title = label;
        frame.style.cssText = "position:fixed;right:20px;bottom:80px;z-index:2147483647;width:min(420px,calc(100vw - 40px));height:min(640px,calc(100vh - 100px));border:0;border-radius:12px;box-shadow:0 4px 24px #0005;background:Canvas";
        frame.addEventListener("load", () => connect(frame));
        root.append(frame);
      }
      frame.style.display = open ? "block" : "none";
      button.textContent = open ? "Close" : label;
      button.setAttribute("aria-expanded", String(open));
      rememberOpen(open);
    };
    button.addEventListener("click", () => setOpen(!isOpen));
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

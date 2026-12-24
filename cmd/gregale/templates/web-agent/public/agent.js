// Adds the agent to a website:
//   <script src="https://<your-app>/agent.js" data-label="Ask us" defer></script>
// It adds a button that opens the chat in a frame, so the chat and your page
// cannot read each other.
(() => {
  const script = document.currentScript;
  if (!script || document.getElementById("gregale-web-agent")) return;
  const origin = new URL(script.src).origin;
  const label = script.dataset.label || "Chat";
  const color = script.dataset.color || "#1f6feb";

  const mount = () => {
    const host = document.createElement("div");
    host.id = "gregale-web-agent";
    const root = host.attachShadow({ mode: "closed" });
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = label;
    button.setAttribute("aria-expanded", "false");
    button.style.cssText = "position:fixed;right:20px;bottom:20px;z-index:2147483647;border:0;border-radius:24px;padding:12px 20px;font:600 15px system-ui,sans-serif;color:#fff;cursor:pointer;box-shadow:0 2px 12px #0004";
    button.style.background = color;
    let frame = null;
    const toggle = () => {
      if (!frame) {
        // Loaded on the first click, so the agent stays parked until someone
        // wants to talk to it.
        frame = document.createElement("iframe");
        frame.src = `${origin}/`;
        frame.title = label;
        frame.hidden = true;
        frame.style.cssText = "position:fixed;right:20px;bottom:80px;z-index:2147483647;width:min(380px,calc(100vw - 40px));height:min(560px,calc(100vh - 100px));border:0;border-radius:12px;box-shadow:0 4px 24px #0005;background:Canvas";
        root.append(frame);
      }
      frame.hidden = !frame.hidden;
      frame.style.display = frame.hidden ? "none" : "block";
      button.textContent = frame.hidden ? label : "Close";
      button.setAttribute("aria-expanded", String(!frame.hidden));
    };
    button.addEventListener("click", toggle);
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && frame && !frame.hidden) toggle();
    });
    root.append(button);
    document.body.append(host);
  };
  if (document.body) mount();
  else document.addEventListener("DOMContentLoaded", mount);
})();

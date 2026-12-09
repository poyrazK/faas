// Hosted consumer credentials page (ADR-20261206150000). Builds the DOM
// with textContent only: labels come from the API's owner.
(function () {
  "use strict";
  var token = new URLSearchParams(location.search).get("token") || "";
  // Keep the token out of the address bar, history and any later referrer.
  history.replaceState(null, "", location.pathname);
  var base = location.pathname;
  var status = document.getElementById("status");
  var root = document.getElementById("fields");

  function say(text) { status.textContent = text; }

  function problem(res) {
    return res.json().then(function (p) { return p.detail || p.title || ("HTTP " + res.status); },
      function () { return "HTTP " + res.status; });
  }

  function send(method, name, body) {
    body.token = token;
    return fetch(base + "/" + encodeURIComponent(name), {
      method: method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(body)
    }).then(function (res) {
      if (res.ok) { return load(); }
      return problem(res).then(say);
    });
  }

  function row(c) {
    var box = document.createElement("section");
    var h = document.createElement("h2");
    h.textContent = c.label + (c.required ? "" : " (optional)");
    box.appendChild(h);
    var state = document.createElement("p");
    state.textContent = c.set ? "Set " + new Date(c.updated_at).toLocaleString() : "Not set";
    box.appendChild(state);
    if (c.help_url && c.help_url.indexOf("https://") === 0) {
      var a = document.createElement("a");
      a.href = c.help_url; a.rel = "noopener noreferrer"; a.target = "_blank";
      a.textContent = "Where do I get this?";
      box.appendChild(a);
    }
    var input = document.createElement("input");
    input.type = "password"; input.autocomplete = "off"; input.spellcheck = false;
    input.setAttribute("aria-label", c.label);
    box.appendChild(input);
    var save = document.createElement("button");
    save.type = "button"; save.textContent = c.set ? "Replace" : "Save";
    save.addEventListener("click", function () {
      if (!input.value) { say("Paste a value first."); return; }
      var v = input.value; input.value = "";
      send("PUT", c.name, { value: v });
    });
    box.appendChild(save);
    if (c.set) {
      var del = document.createElement("button");
      del.type = "button"; del.textContent = "Remove";
      del.addEventListener("click", function () { send("DELETE", c.name, {}); });
      box.appendChild(del);
    }
    return box;
  }

  function load() {
    return fetch(base + "/state?token=" + encodeURIComponent(token)).then(function (res) {
      if (!res.ok) { return problem(res).then(say); }
      return res.json().then(function (data) {
        root.replaceChildren();
        var missing = 0;
        data.credentials.forEach(function (c) {
          if (c.required && !c.set) { missing++; }
          root.appendChild(row(c));
        });
        say(missing ? missing + " required credential(s) missing." : "All set. You can close this page and retry your request.");
      });
    }, function () { say("Could not reach the server."); });
  }

  load();
})();

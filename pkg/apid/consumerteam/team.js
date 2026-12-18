// Hosted consumer team page (ADR-20261209184216 §6). Builds the DOM with
// textContent only: addresses come from team members.
(function () {
  "use strict";
  var token = new URLSearchParams(location.search).get("token") || "";
  // Keep the token out of the address bar, history and any later referrer.
  history.replaceState(null, "", location.pathname);
  var base = location.pathname;
  var status = document.getElementById("status");
  var you = "", yourRole = "";

  function say(text) { status.textContent = text; }

  function problem(res) {
    return res.json().then(function (p) { return p.detail || p.title || ("HTTP " + res.status); },
      function () { return "HTTP " + res.status; });
  }

  function send(method, path, body) {
    body.token = token;
    return fetch(base + path, {
      method: method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(body)
    }).then(function (res) {
      if (!res.ok) { return problem(res).then(function (t) { say(t); return null; }); }
      say("");
      return res.status === 204 ? {} : res.json();
    });
  }

  function el(tag, text) { var e = document.createElement(tag); if (text) { e.textContent = text; } return e; }

  function button(text, onClick) {
    var b = el("button", text); b.type = "button"; b.addEventListener("click", onClick); return b;
  }

  function row(m) {
    var box = el("div");
    var label = (m.email || "(no address)") + " · " + m.role + (m.status === "invited" ? " · invited" : "");
    if (m.monthly_unit_cap > 0) { label += " · cap " + m.monthly_unit_cap + " units/month"; }
    if (m.id === you) { label += " (you)"; }
    box.appendChild(el("span", label + " "));
    if (m.role === "owner") { return box; }
    if (m.status === "active") {
      var other = m.role === "admin" ? "member" : "admin";
      box.appendChild(button("Make " + other, function () { send("PATCH", "/members/" + encodeURIComponent(m.id), { role: other }).then(reload); }));
      box.appendChild(button("Set cap", function () {
        var v = prompt("Monthly unit cap for this member (0 for none)", String(m.monthly_unit_cap || 0));
        if (v === null) { return; }
        var n = parseInt(v, 10);
        if (isNaN(n) || n < 0) { say("Enter 0 or a positive number."); return; }
        send("PATCH", "/members/" + encodeURIComponent(m.id), { monthly_unit_cap: n }).then(reload);
      }));
      if (yourRole === "owner") {
        box.appendChild(button("Make owner", function () {
          if (!confirm("Make " + (m.email || "this member") + " the owner? You become an admin.")) { return; }
          send("POST", "/transfer", { member_id: m.id }).then(reload);
        }));
      }
    }
    box.appendChild(button(m.status === "invited" ? "Cancel invite" : "Remove", function () {
      send("DELETE", "/members/" + encodeURIComponent(m.id), {}).then(reload);
    }));
    return box;
  }

  function load() {
    return fetch(base + "/state?token=" + encodeURIComponent(token)).then(function (res) {
      if (!res.ok) { return problem(res).then(say); }
      return res.json().then(function (t) {
        you = t.you; yourRole = t.your_role;
        document.getElementById("seats").textContent = t.seats_used + " of " + t.seats + " seats used";
        var root = document.getElementById("members");
        root.textContent = "";
        t.members.forEach(function (m) { root.appendChild(row(m)); });
      });
    }, function () { say("Network error; reload the page."); });
  }

  function loadUsage() {
    return fetch(base + "/usage?token=" + encodeURIComponent(token)).then(function (res) {
      if (!res.ok) { return; }
      return res.json().then(function (u) {
        var root = document.getElementById("usage");
        root.textContent = "";
        u.members.forEach(function (m) {
          root.appendChild(el("div", (m.email || m.role) + ": " + m.requests + " requests, " + m.billable_units + " units"));
        });
      });
    });
  }

  function reload() { load(); loadUsage(); }

  document.getElementById("invite").addEventListener("click", function () {
    var email = document.getElementById("email").value.trim();
    if (!email) { say("Enter an email address."); return; }
    send("POST", "/members", { email: email, role: document.getElementById("role").value }).then(function (out) {
      if (!out) { return; }
      document.getElementById("email").value = "";
      document.getElementById("joinurl").textContent = out.emailed ? "Invite sent." :
        "Send them this link (valid 7 days, shown once): " + out.join_url;
      reload();
    });
  });

  if (!token) { say("This link has no token in it; ask for a new one with your key."); return; }
  reload();
})();

// Consumer team join page (ADR-20261209184216 §4). Builds the DOM with
// textContent only.
(function () {
  "use strict";
  var token = new URLSearchParams(location.search).get("token") || "";
  // Keep the token out of the address bar, history and any later referrer.
  history.replaceState(null, "", location.pathname);
  var status = document.getElementById("status");
  var button = document.getElementById("join");

  function say(text) { status.textContent = text; }

  if (!token) { say("This link has no invite in it; open the link from your invite again."); button.hidden = true; return; }

  button.addEventListener("click", function () {
    button.disabled = true;
    say("Joining…");
    fetch(location.pathname, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token: token })
    }).then(function (res) {
      return res.json().then(function (body) { return { ok: res.ok, body: body }; },
        function () { return { ok: false, body: { title: "HTTP " + res.status } }; });
    }).then(function (out) {
      if (!out.ok) { say(out.body.detail || out.body.title); button.disabled = false; return; }
      say("");
      button.hidden = true;
      document.getElementById("done").hidden = false;
      var next = document.getElementById("next");
      if (out.body.oauth) {
        next.textContent = "Connect this server in your MCP client and sign in with the address you were invited at. " +
          "Your account joins the team on your first sign-in.";
        return;
      }
      next.textContent = "This is your key. Copy it now: it is shown only once. Use it as a Bearer token.";
      document.getElementById("key").textContent = out.body.key;
    }, function () { say("Network error; try again."); button.disabled = false; });
  });
})();

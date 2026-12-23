// Tenant plan page (ADR-20261219084814 §4). Static: everything it shows
// comes from the same-origin JSON API and is written with textContent. The
// link's token proves which customer this is; it is never stored.
"use strict";

(function () {
  const base = "/v1/platform-tenant-upgrade";
  const token = new URLSearchParams(window.location.search).get("token") || "";
  const $ = (id) => document.getElementById(id);
  let current = "";
  let listed = false; // whether any plan shown lists its features

  function show(id) {
    for (const view of ["form-view", "message-view"]) {
      $(view).hidden = view !== id;
    }
  }

  function message(title, text) {
    $("title").textContent = title;
    $("message").textContent = text;
    show("message-view");
  }

  async function call(method, path, body) {
    const res = await fetch(base + path, {
      method: method,
      headers: body ? { "Content-Type": "application/json" } : {},
      body: body ? JSON.stringify(body) : undefined,
      credentials: "omit",
      cache: "no-store",
    });
    let data = null;
    try {
      data = await res.json();
    } catch (e) {
      data = null;
    }
    return { status: res.status, data: data || {} };
  }

  function money(currency, millicents) {
    const amount = millicents / 100000;
    try {
      return new Intl.NumberFormat(undefined, { style: "currency", currency: currency, maximumFractionDigits: 6 }).format(amount);
    } catch (e) {
      return currency + " " + amount;
    }
  }

  // features says what a plan includes. A plan without a list includes
  // everything, which is worth saying only next to a plan that does not.
  function features(plan) {
    if (!plan.features) return listed ? "Includes every feature" : "";
    return plan.features.length ? "Includes " + plan.features.map((f) => f.name).join(", ") : "";
  }

  function terms(plan) {
    const lines = [];
    const unit = (plan.unit || "request").replace(/^app:/, "").replace(/_/g, " ");
    if (plan.tiers && plan.tiers.length) {
      lines.push("Tiered pricing per " + unit);
    } else {
      let line = money(plan.currency, plan.price_millicents_per_unit) + " per " + unit;
      if (plan.included_units_per_month) line += ", " + plan.included_units_per_month.toLocaleString() + " included each month";
      lines.push(line);
    }
    if (plan.base_fee_millicents_per_month) lines.push(money(plan.currency, plan.base_fee_millicents_per_month) + " per month");
    if (plan.minimum_millicents_per_month) lines.push("Minimum " + money(plan.currency, plan.minimum_millicents_per_month) + " per month");
    if (plan.request_budget) {
      const b = plan.request_budget;
      if (b.max_requests_per_minute) lines.push(b.max_requests_per_minute.toLocaleString() + " requests per minute");
      if (b.max_requests_per_day) lines.push(b.max_requests_per_day.toLocaleString() + " requests per day");
    }
    if (plan.ai_customer_daily_token_limit) lines.push(plan.ai_customer_daily_token_limit.toLocaleString() + " AI tokens per day");
    if (plan.ai_customer_daily_cost_limit_millicents) lines.push(money("USD", plan.ai_customer_daily_cost_limit_millicents) + " of AI per day");
    const included = features(plan);
    if (included) lines.push(included);
    return lines;
  }

  function render(data) {
    current = data.current ? data.current.id : "";
    listed = [data.current].concat(data.offered || []).some((plan) => plan && plan.features);
    $("title").textContent = data.current ? "Your plan: " + data.current.name : "Pick a plan";
    if (data.current) {
      $("current").textContent = terms(data.current).join(" · ");
      $("current").hidden = false;
    }
    if (data.pending_change) {
      const when = new Date(data.pending_change.effective_from).toLocaleDateString();
      $("pending").textContent = "Moving to " + data.pending_change.plan_name + " on " + when + ". Pick your current plan to stay on it.";
      $("pending").hidden = false;
    }
    if (!data.can_change) {
      message($("title").textContent, "Your provider set this plan. Ask them to change it.");
      return;
    }
    if (!data.offered || data.offered.length === 0) {
      message($("title").textContent, "There are no other plans to pick.");
      return;
    }
    const fieldset = $("plans");
    for (const plan of data.offered) {
      const label = document.createElement("label");
      label.className = "plan";
      const input = document.createElement("input");
      input.type = "radio";
      input.name = "plan";
      input.value = plan.id;
      input.checked = plan.id === current;
      const name = document.createElement("strong");
      name.textContent = plan.name + (plan.id === current ? " (current)" : "");
      const detail = document.createElement("span");
      detail.className = "muted";
      detail.textContent = terms(plan).join(" · ");
      label.append(input, name, detail);
      fieldset.append(label);
    }
    show("form-view");
  }

  async function submit(event) {
    event.preventDefault();
    const picked = document.querySelector("input[name=plan]:checked");
    if (!picked) {
      $("form-error").textContent = "Pick a plan.";
      $("form-error").hidden = false;
      return;
    }
    $("submit").disabled = true;
    const res = await call("POST", "/plan-changes", { token: token, plan_id: picked.value });
    $("submit").disabled = false;
    if (res.status !== 200) {
      $("form-error").textContent = res.data.detail || "The plan could not be changed.";
      $("form-error").hidden = false;
      return;
    }
    const when = new Date(res.data.effective_from).toLocaleString();
    if (res.data.kind === "upgrade") message("Plan changed", "You are on " + res.data.plan_name + " from " + when + ".");
    else if (res.data.kind === "downgrade") message("Plan change scheduled", "You move to " + res.data.plan_name + " on " + when + ".");
    else message("Plan kept", "You stay on " + res.data.plan_name + ".");
  }

  async function start() {
    if (!token) {
      message("Link incomplete", "Open the full link you were sent.");
      return;
    }
    const res = await call("GET", "/plans?token=" + encodeURIComponent(token));
    if (res.status !== 200) {
      message("Link invalid", res.data.detail || "This link is invalid or expired.");
      return;
    }
    render(res.data);
    $("change-form").addEventListener("submit", submit);
  }

  start();
})();

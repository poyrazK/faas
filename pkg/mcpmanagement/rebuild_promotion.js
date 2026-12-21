function rollbackInProgress(watch) {
  const r = watch?.promotion?.rollback;
  return r?.operation_id && (["preparing", "ready", "routing"].includes(r.status) || r.verification?.status === "pending");
}

function repairVerificationInProgress(watch) {
  return watch?.repair?.production?.status === "verification_pending";
}

function rebuildApprovalURL(approval, watch, isID) {
  if (!isID(approval?.id)) throw new Error();
  const url = new URL(approval.review_url);
  if (url.origin !== new URL(watch.observation.release_url).origin || url.protocol !== "https:" ||
      url.username || url.password || url.pathname !== "/cli-auth" ||
      url.searchParams.get("agent_approval") !== approval.id) throw new Error();
  return url.href;
}

const rebuildIncidentSchema = "gregale.mcp.incident/v1";

function isRebuildPreviewVerification(value) {
  return typeof value?.verified === "boolean" && typeof value.checked_path === "string" && typeof value.root_slug === "string";
}

function rebuildRepairPanel(root, isID, call, refresh) {
  root.innerHTML = `
    <summary>Continue repair</summary>
    <p><a data-repair-pr target="_blank" rel="noopener noreferrer">Open draft pull request</a></p>
    <p data-repair-identity></p>
    <p data-repair-status role="status"></p>
    <button type="button" hidden>Verify fix preview</button>
    <p><a data-repair-preview target="_blank" rel="noopener noreferrer" hidden>Open exact fix preview</a></p>
    <div data-repair-production hidden></div>`;
  const link = root.querySelector("[data-repair-pr]");
  const previewLink = root.querySelector("[data-repair-preview]");
  const identity = root.querySelector("[data-repair-identity]");
  const status = root.querySelector("[data-repair-status]");
  const button = root.querySelector("button");
  const tool = "gregale_verify_preview";
  const labels = {
    pending_preview: "Waiting for the private fix preview",
    commit_changed: "The PR head changed. Review the new commit and verify its own preview.",
    unavailable: "The current draft preview could not be confirmed.",
    merged: "Repair pull request merged",
    awaiting_verification: "Ready to verify the original GET",
    verified: "Fix preview verified",
    failed: "Fix preview check failed",
  };
  let selected, busy = false;
  const production = root.querySelector("[data-repair-production]");
  const updateProduction = rebuildRepairProduction(production, isID, call, refresh);

  button.addEventListener("click", async () => {
    if (!selected || busy || button.hidden) return;
    const before = selected;
    const samePreview = () => selected && Object.keys(before).every(key => selected[key] === before[key]);
    busy = button.disabled = true;
    status.textContent = "Checking the exact fix preview…";
    let uncertain = false;
    try {
      const result = await call(tool, before);
      uncertain = !!result?.isError;
    } catch {
      uncertain = true;
    } finally {
      busy = button.disabled = false;
    }
    if (samePreview()) {
      await refresh();
      if (uncertain && samePreview()) {
        status.textContent = "Could not confirm the check. Refresh the rebuild or try again.";
      }
    }
  });

  return (watch, tools) => {
    const r = watch?.repair;
    const match = typeof r?.preview === "string" && r.preview.match(/^pr-([1-9][0-9]*)-([a-z0-9-]+)$/);
    const pr = match && match[2] === watch.app && "https://github.com/" + watch.repository + "/pull/" + match[1];
    const valid = pr && r.app === watch.app && r.pull_request_url === pr && r.path === watch.probe_path &&
      r.promotion_attempt_id === watch.promotion?.attempt_id && /^[a-f0-9]{40}$/.test(r.fix_commit) &&
      typeof labels[r.status] === "string";
    root.hidden = !valid;
    selected = undefined;
    updateProduction(valid && r.status === "merged" ? watch : undefined, tools);
    if (!valid) return;
    if (r.status === "merged" && !root.dataset.merged) root.open = true;
    root.dataset.merged = r.status === "merged" ? "true" : "";
    link.href = pr;
    link.textContent = r.status === "merged" ? "Open merged pull request" : "Open draft pull request";
    previewLink.hidden = true;
    previewLink.removeAttribute("href");
    if (isID(r.deployment_id) && r.review_url) {
      try {
        const url = new URL(r.review_url);
        const dashboard = new URL(watch.observation.release_url);
        if (url.origin === dashboard.origin && url.protocol === "https:" && !url.username && !url.password && !url.search &&
            url.pathname === "/dashboard/apps/" + r.preview + "/deployments/" + r.deployment_id &&
            url.hash === "#preview-response") {
          previewLink.href = url.href;
          previewLink.hidden = false;
        }
      } catch {}
    }
    identity.textContent = [r.fix_commit, r.deployment_id].filter(Boolean).join(" · ");
    const proof = r.verification;
    const sameProof = isID(r.deployment_id) && isRebuildPreviewVerification(proof) && proof.root_slug === r.preview &&
      proof.commit_sha === r.fix_commit && proof.deployment_id === r.deployment_id && proof.checked_path === r.path &&
      Number.isInteger(proof.http_status);
    const passed = sameProof && proof.verified && proof.http_status >= 200 && proof.http_status < 300;
    status.textContent = (r.status === "verified" && !passed ? labels.unavailable : labels[r.status]) +
      (sameProof && (r.status === "failed" || passed) ? " · GET " + r.path + " · HTTP " + proof.http_status : "");
    const a = tools && watch.verify_repair;
    const args = a?.arguments;
    if (["awaiting_verification", "failed"].includes(r.status) && isID(r.deployment_id) &&
        a?.tool === tool && args?.app === watch.app && args.preview === r.preview &&
        args.head === r.fix_commit && args.path === r.path && args.deployment_id === r.deployment_id) {
      selected = {app: watch.app, preview: r.preview, head: r.fix_commit, path: r.path, deployment_id: r.deployment_id};
    }
    button.hidden = !selected;
    button.disabled = busy;
  };
}

function rebuildRepairProduction(root, isID, call, refresh) {
  root.innerHTML = `
    <p data-merge></p>
    <p data-candidate></p>
    <p data-status role="status"></p>
    <button type="button" data-review hidden>Review repair promotion</button>
    <button type="button" data-apply hidden>Promote repair to production</button>
    <a data-approval target="_blank" rel="noopener noreferrer" hidden>Open production approval</a>`;
  const field = name => root.querySelector("[data-" + name + "]");
  const labels = {
    waiting_for_merge_record: "Waiting for the retained merge record",
    preview_verification_required: "The merged repair needs a retained check of the exact preview",
    waiting_for_candidate: "Waiting for the production release built from this merge",
    waiting_for_staged_candidate: "Waiting for the staged repair to pass its release checks",
    candidate_unavailable: "The original repair candidate is unavailable",
    awaiting_staged_check: "Check the original GET on the staged repair",
    awaiting_promotion: "Ready for repair promotion review",
    verification_pending: "Production repair verification pending",
    verification_unavailable: "Production repair proof is unavailable",
    superseded: "Production traffic changed before verification",
    verified: "Production repair verified",
    failed: "Production repair check failed",
  };
  const readyStates = ["awaiting_staged_check", "awaiting_promotion"];
  const planTool = "gregale_plan_promotion";
  const attemptID = id => /^[a-f0-9]{32}$/.test(id || "");
  let watch, key, tools, planID, approvalURL, message, busy = false;

  function render() {
    const repair = watch?.repair;
    const p = repair?.production;
    const valid = p?.pull_request_url === repair?.pull_request_url && p?.path === repair?.path &&
      /^[a-f0-9]{40}$/.test(p?.merge_commit_sha || "") && Object.hasOwn(labels, p?.status);
    root.hidden = !valid;
    if (!valid) return;
    field("merge").textContent = "Merge " + p.merge_commit_sha;
    const parts = [];
    if (isID(p.deployment_id)) parts.push("Candidate " + p.deployment_id);
    if (attemptID(p.promotion_attempt_id)) parts.push("Promotion " + p.promotion_attempt_id);
    else if (readyStates.includes(p.status) && isID(p.predecessor_deployment_id)) parts.push("Serving " + p.predecessor_deployment_id);
    field("candidate").textContent = parts.join(" · ");
    const proof = p.verification;
    const exact = isID(p.deployment_id) && proof?.status === p.status && proof.expected_deployment_id === p.deployment_id &&
      proof.observed_deployment_id === p.deployment_id && Number.isInteger(proof.http_status) &&
      (p.status === "verified" ? proof.http_status >= 200 && proof.http_status < 300 :
        p.status === "failed" && proof.http_status >= 300 && proof.http_status <= 599);
    const proofLabel = exact ? " · GET " + p.path + " · HTTP " + proof.http_status + " from " + proof.observed_deployment_id : "";
    const stage = p.staging;
    const staged = p.status === "awaiting_promotion" && stage?.path === p.path && stage.status === "verified" &&
      Number.isInteger(stage.http_status) && stage.http_status >= 200 && stage.http_status < 300;
    field("status").textContent = message || (p.status === "verified" && !exact ? labels.verification_unavailable : labels[p.status]) +
      (staged ? " · staged GET " + p.path + " · HTTP " + stage.http_status : proofLabel);
    const ref = tools && watch.review_repair;
    const canReview = readyStates.includes(p.status) && isID(p.deployment_id) && isID(p.predecessor_deployment_id) &&
      p.predecessor_deployment_id !== p.deployment_id && ref?.tool === planTool && ref.arguments?.app === watch.app &&
      ref.arguments.repair_promotion_attempt_id === repair.promotion_attempt_id && attemptID(repair.promotion_attempt_id);
    field("review").hidden = !canReview || !!planID;
    field("review").textContent = p.status === "awaiting_staged_check" ? "Check staged repair" : "Review repair promotion";
    field("apply").hidden = !canReview || !planID;
    field("apply").textContent = approvalURL ? "Continue after approval" : "Promote repair to production";
    field("approval").hidden = !canReview || !approvalURL;
    if (!field("approval").hidden) field("approval").href = approvalURL;
    field("review").disabled = field("apply").disabled = busy;
  }

  async function promote(review) {
    if (busy || root.hidden || field(review ? "review" : "apply").hidden) return;
    const before = watch;
    const selectedKey = key;
    const p = before.repair.production;
    busy = true;
    render();
    try {
      const result = review ? await call(planTool, before.review_repair.arguments) :
        await call("gregale_promote_deployment", {plan_id: planID});
      if (key !== selectedKey) return;
      const value = typeof result?.structuredContent === "string" ? JSON.parse(result.structuredContent) : result?.structuredContent;
      if (result?.isError) {
        if (!review && value?.code === "approval_required") {
          approvalURL = rebuildApprovalURL(value.approval, before, isID);
          message = "Approve the reviewed repair promotion, then continue with this plan.";
          return;
        }
        if (!review && ["plan_stale", "traffic_serving_changed", "release_review_changed"].includes(value?.code)) {
          planID = approvalURL = "";
        }
        message = value?.message || "Could not confirm the repair promotion. Refresh the rebuild.";
      } else if (review) {
        const selected = value?.repair_verification;
        if (!/^[a-f0-9]{64}$/.test(value?.plan_id || "") || value.app !== before.app || value.scope !== "default" ||
            value.target_deployment_id !== p.deployment_id || value.expected_current_deployment_id !== p.predecessor_deployment_id ||
            value.pull_request_url !== p.pull_request_url || value.repair_path !== p.path || value.verify_production !== true ||
            selected?.from_promotion !== before.repair.promotion_attempt_id || selected.fix_commit_sha !== before.repair.fix_commit ||
            !isID(selected.preview_deployment_id)) {
          message = "The review did not match the saved repair.";
          return;
        }
        planID = value.plan_id;
        message = "Staged GET " + p.path + " passed. Confirm to send production traffic to this repair.";
      } else {
        message = "Reading production repair status…";
      }
    } catch {
      message = "Could not confirm the repair promotion. Refresh the rebuild.";
    } finally {
      busy = false;
      if (!review) await refresh();
      render();
    }
  }

  field("review").addEventListener("click", () => promote(true));
  field("apply").addEventListener("click", () => promote(false));
  return (next, serverTools) => {
    const p = next?.repair?.production;
    const nextKey = p && JSON.stringify([next.id, next.app, next.repair.promotion_attempt_id, next.repair.fix_commit,
      p.status, p.merge_commit_sha, p.deployment_id, p.predecessor_deployment_id, p.promotion_attempt_id]);
    if (key !== nextKey) planID = approvalURL = message = "";
    key = nextKey;
    watch = next;
    tools = serverTools;
    render();
  };
}

function rebuildInvestigationPanel(root, isID, call) {
  root.innerHTML = `
    <p data-investigation-check></p>
    <button type="button" hidden>Investigate failed check</button>
    <code hidden></code>
    <p data-investigation-status role="status" hidden></p>
    <p data-investigation-request hidden></p>
    <pre aria-label="Correlated runtime logs" hidden></pre>`;
  const button = root.querySelector("button");
  const command = root.querySelector("code");
  const check = root.querySelector("[data-investigation-check]");
  const status = root.querySelector("[data-investigation-status]");
  const request = root.querySelector("[data-investigation-request]");
  const logs = root.querySelector("pre");
  const tool = "gregale_get_incident_bundle";
  let selected;

  function showStatus(message) {
    status.textContent = message;
    status.hidden = !message;
  }

  button.addEventListener("click", async () => {
    const before = selected;
    if (!before?.canRead || button.disabled) return;
    button.disabled = true;
    request.hidden = logs.hidden = true;
    request.textContent = logs.textContent = "";
    showStatus("Reading the original request…");
    try {
      const result = await call(tool, {app: before.app, promotion_attempt_id: before.attempt, include_runtime_logs: true});
      if (selected !== before) return;
      const content = result?.structuredContent;
      const value = typeof content === "string" ? JSON.parse(content) : content;
      if (result?.isError && value?.code === "promotion_request_evidence_unavailable") {
        showStatus("The original request and its runtime logs are unavailable.");
        return;
      }
      const evidence = value?.evidence?.result?.request;
      if (result?.isError || value?.schema_version !== rebuildIncidentSchema || value.evidence?.status !== "ok" ||
          value.app !== before.app || value.promotion_attempt_id !== before.attempt ||
          evidence?.app !== before.app || evidence.app_id !== value.app_id || evidence.deployment_id !== before.deployment ||
          evidence.method !== "GET" || evidence.status !== before.httpStatus ||
          !/^[a-f0-9]{12}7[a-f0-9]{3}[89ab][a-f0-9]{15}$/.test(evidence.request_id) ||
          evidence.lookup_identifier !== evidence.request_id) throw new Error();
      request.textContent = "Request " + evidence.request_id;
      request.hidden = false;
      const rows = value.runtime_logs?.lines;
      const messages = Array.isArray(rows) ? rows.slice(0, 20)
        .filter(line => typeof line?.message === "string").map(line => line.message.slice(0, 512)) : [];
      logs.textContent = messages.join("\n");
      logs.hidden = messages.length === 0;
      showStatus(logs.hidden ? "No correlated runtime logs are available." :
        (value.runtime_logs.truncated ? "Showing a limited excerpt of correlated runtime logs." : "Correlated runtime logs"));
    } catch {
      if (selected === before) showStatus("Could not read the original request. Try again.");
    } finally {
      if (selected === before) button.disabled = false;
    }
  });

  return (watch, tools) => {
    const p = watch?.promotion, f = p?.failure;
    const valid = f && /^[a-z0-9][a-z0-9-]*$/.test(watch.app) && isID(p.deployment_id) && p.deployment_id === watch.deployment_id &&
      p.attempt_id && /^[a-f0-9]{32}$/.test(p.attempt_id) && typeof f.path === "string" && f.path === watch.probe_path &&
      Number.isInteger(f.http_status) && f.http_status >= 300 && f.http_status <= 599;
    const action = tools && watch?.diagnose_failure;
    const canRead = !!valid && f.request_captured === true && action?.tool === tool &&
      action.arguments?.app === watch.app && action.arguments.promotion_attempt_id === p.attempt_id &&
      action.arguments.include_runtime_logs === true;
    check.hidden = !!p?.rollback;
    const key = valid ? JSON.stringify([watch.id, watch.app, p.deployment_id, p.attempt_id, f.path, f.http_status, f.request_captured]) : "";
    if (selected?.key === key && selected.canRead === canRead) return;
    selected = valid ? {key, canRead, app: watch.app, attempt: p.attempt_id, deployment: p.deployment_id, httpStatus: f.http_status} : undefined;
    root.hidden = !valid;
    request.hidden = logs.hidden = true;
    request.textContent = logs.textContent = "";
    showStatus("");
    if (!valid) return;
    check.textContent = "Original production GET " + f.path + " · HTTP " + f.http_status + " · " + p.deployment_id;
    button.hidden = !canRead;
    button.disabled = false;
    command.hidden = canRead || f.request_captured !== true;
    command.textContent = command.hidden ? "" : "gregale release diagnose --app " + watch.app + " --from-promotion " + p.attempt_id;
    if (f.request_captured !== true) showStatus("No request ID was captured for this check.");
  };
}

function rebuildDraftSubmissionPanel(root, isID, call, refresh) {
  root.innerHTML = `
    <summary>Review fix</summary>
    <p data-base></p>
    <p data-head></p>
    <p data-check></p>
    <p><a data-diff target="_blank" rel="noopener noreferrer">Open exact GitHub diff</a></p>
    <pre data-patch hidden></pre>
    <ul data-files hidden></ul>
    <p data-status role="status"></p>
    <button type="button" hidden>Open draft pull request</button>
    <a data-approval target="_blank" rel="noopener noreferrer" hidden>Open draft approval</a>`;
  const field = name => root.querySelector("[data-" + name + "]");
  const button = root.querySelector("button");
  const tool = "gregale_publish_repair_draft";
  const sha = value => typeof value === "string" && /^[a-f0-9]{40}$/.test(value);
  let selected, reviewID, stale, busy = false, approvalURL = "";

  button.addEventListener("click", async () => {
    if (!selected || busy || button.hidden) return;
    const before = selected;
    busy = button.disabled = true;
    field("status").textContent = "Opening the reviewed draft…";
    try {
      const result = await call(tool, before.args);
      if (reviewID !== before.args.review_id) return;
      const value = typeof result?.structuredContent === "string" ? JSON.parse(result.structuredContent) : result?.structuredContent;
      if (result?.isError && value?.code === "approval_required") {
        approvalURL = rebuildApprovalURL(value.approval, before.watch, isID);
        field("approval").href = approvalURL;
        field("approval").hidden = false;
        field("status").textContent = "Approve the exact draft submission, then continue.";
        button.textContent = "Continue after approval";
        return;
      }
      if (result?.isError && value?.code === "release_review_changed") {
        stale = reviewID;
        field("status").textContent = "The GitHub base or head changed. Review the updated fix before opening a draft.";
        field("approval").hidden = button.hidden = true;
        return;
      }
      await refresh();
      if (result?.isError && reviewID === before.args.review_id) {
        field("status").textContent = ["github_pull_request_write_required", "github_repair_write_required"].includes(value?.code)
          ? "Check GitHub write access and repository rules, then resume."
          : "GitHub has not confirmed publication. Resume this submission.";
      }
    } catch {
      if (reviewID === before.args.review_id) {
        field("status").textContent = "Could not confirm the draft. Refresh this rebuild to recover the submission.";
        await refresh();
      }
    } finally {
      busy = button.disabled = false;
    }
  });

  return (watch, tools) => {
    const plan = watch?.repair_submission;
    const diff = plan && sha(plan.fix_commit) && "https://github.com/" + plan.repository + "/compare/" + plan.base_commit + "..." + plan.fix_commit;
    const hosted = plan?.publish_branch === true && /^[a-f0-9]{32}$/.test(plan.validation_run_id) &&
      plan.branch === "gregale/repair/" + plan.validation_run_id;
    const identity = diff ? plan.compare_url === diff : hosted && !plan.fix_commit && !plan.compare_url;
    const valid = plan && typeof plan.repository === "string" && typeof watch.repository === "string" &&
      plan.repository.toLowerCase() === watch.repository.toLowerCase() && /^[a-zA-Z0-9_.-]+\/[a-zA-Z0-9_.-]+$/.test(plan.repository) &&
      plan.app === watch.app && plan.promotion_attempt_id === watch.promotion?.attempt_id && plan.path === watch.probe_path &&
      sha(plan.base_commit) && identity && sha(plan.tested_source_tree) &&
      /^[a-f0-9]{64}$/.test(plan.review_id) && Number.isInteger(plan.local_http_status) &&
      plan.local_http_status >= 200 && plan.local_http_status < 300 && ["review", "publication_pending"].includes(plan.status);
    root.hidden = !valid;
    selected = undefined;
    if (!valid) {
      reviewID = stale = "";
      approvalURL = "";
      return;
    }
    if (reviewID !== plan.review_id) {
      reviewID = plan.review_id;
      approvalURL = "";
      root.open = true;
    }
    if (plan.status === "publication_pending") approvalURL = "";
    field("base").textContent = "Production base " + plan.base_branch + " · " + plan.base_commit;
    field("head").textContent = hosted && !plan.fix_commit ? "Branch to create " + plan.branch :
      "Fix " + plan.branch + " · " + plan.fix_commit;
    field("check").textContent = (plan.validation_run_id ? "Sandbox-verified GET " : "CLI-reported GET ") + plan.path + " · HTTP " + plan.local_http_status + " · tree " + plan.tested_source_tree;
    field("diff").hidden = !diff;
    if (diff) field("diff").href = diff;
    else field("diff").removeAttribute("href");
    field("patch").textContent = hosted && typeof plan.patch === "string" ? plan.patch : "";
    field("patch").hidden = !field("patch").textContent;
    const files = field("files");
    files.replaceChildren();
    for (const file of Array.isArray(plan.files) ? plan.files.slice(0, 20) : []) {
      if (typeof file.path !== "string" || !Number.isInteger(file.additions) || !Number.isInteger(file.deletions)) continue;
      const item = document.createElement("li");
      item.textContent = file.path + " · +" + file.additions + " −" + file.deletions;
      files.append(item);
    }
    files.hidden = files.childElementCount === 0;
    field("status").textContent = stale === reviewID ? "Review the updated fix before opening a draft." :
      plan.status === "publication_pending" ? "Waiting for GitHub to confirm the draft." : "";
    const ref = tools && watch.publish_repair_draft;
    const args = ref?.arguments;
    if (stale !== reviewID && ref?.tool === tool && args?.app === watch.app &&
        args.promotion_attempt_id === plan.promotion_attempt_id && args.review_id === plan.review_id) {
      selected = {watch, args: {app: watch.app, promotion_attempt_id: plan.promotion_attempt_id, review_id: plan.review_id}};
    }
    button.hidden = !selected;
    button.disabled = busy;
    button.textContent = approvalURL ? "Continue after approval" :
      plan.status === "publication_pending" ? "Resume draft submission" : "Open draft pull request";
    field("approval").hidden = !selected || !approvalURL;
    if (approvalURL) field("approval").href = approvalURL;
  };
}

function rebuildPromotionPanel({node, isID, call, refresh, openLink}) {
  const root = node("promotion-handoff");
  const investigation = node("production-investigation");
  const updateInvestigation = rebuildInvestigationPanel(investigation, isID, call);
  const repair = node("repair-handoff");
  const updateRepair = rebuildRepairPanel(repair, isID, call, refresh);
  const submission = node("repair-submission-handoff");
  const updateSubmission = rebuildDraftSubmissionPanel(submission, isID, call, refresh);
  for (const panel of [repair, submission]) {
    for (const link of panel.querySelectorAll("a")) link.addEventListener("click", openLink);
  }
  root.innerHTML = `
    <summary>Review promotion</summary>
    <p data-promotion-target></p>
    <p data-promotion-traffic></p>
    <p data-promotion-status role="status" hidden></p>
    <code data-promotion-command hidden></code>
    <button type="button" data-promotion-review hidden>Prepare promotion</button>
    <button type="button" data-promotion-apply hidden>Promote to production</button>
    <button type="button" data-promotion-verify hidden>Resume production verification</button>
    <a data-promotion-approval target="_blank" rel="noopener noreferrer" hidden>Open production approval</a>`;
  const field = name => root.querySelector("[data-promotion-" + name + "]");
  const planTool = "gregale_plan_promotion";
  const rollbackTool = "gregale_plan_rollback";
  const verifyTool = "gregale_verify_production_promotion";
  const attemptID = value => typeof value === "string" && /^[a-f0-9]{32}$/.test(value);
  const isPlanID = value => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
  const labels = {pending: "Production verification pending", verified: "Production verified",
    unavailable: "Production verification unavailable", failed: "Production check failed", superseded: "Production traffic changed"};
  let watch, tools, planID, approvalURL, message, busy = false;

  function render() {
    const p = watch?.promotion;
    const rollback = p?.rollback;
    const ready = p?.status === "ready";
    const valid = p && /^[a-z0-9][a-z0-9-]*$/.test(watch.app) &&
      isID(p.deployment_id) && p.deployment_id === watch.deployment_id &&
      isID(p.predecessor_deployment_id) && p.predecessor_deployment_id === watch.predecessor_deployment_id &&
      p.predecessor_deployment_id !== p.deployment_id &&
      (ready ? watch.observation.phase === "verified" && p.traffic_percent === 0 && p.proposed_traffic_percent === 100 :
        attemptID(p.attempt_id) && typeof labels[p.status] === "string");
    root.hidden = !valid;
    if (!valid) return;
    const action = tools && watch.release_action;
    const args = action?.arguments;
    if (rollback) {
      renderRollback(p, rollback, action, args);
      return;
    }
    const canReview = ready && action?.tool === planTool && args?.app === watch.app &&
      args.deployment_id === p.deployment_id && args.verify_production === true;
    const canVerify = !ready && action?.tool === verifyTool && args?.app === watch.app &&
      args.attempt_id === p.attempt_id && !args.predecessor && !args.repair;
    root.querySelector("summary").textContent = ready ? "Review promotion" : "Production verification";
    field("target").textContent = "Candidate " + p.deployment_id;
    field("traffic").textContent = ready ?
      "Serving release " + p.predecessor_deployment_id + " · move 100% traffic to the candidate" :
      p.traffic_percent + "% production traffic · attempt " + p.attempt_id;
    const proof = p.verification;
    const verified = p.status === "verified" && p.traffic_percent === 100 && proof?.status === "verified" &&
      proof.expected_deployment_id === p.deployment_id && proof.observed_deployment_id === p.deployment_id &&
      Number.isInteger(proof.http_status) && proof.http_status >= 200 && proof.http_status < 300;
    const status = message || (verified ? "Production verified · GET " + watch.probe_path + " · HTTP " + proof.http_status :
      (p.status === "verified" ? labels.unavailable : labels[p.status]));
    field("status").textContent = status || "";
    field("status").hidden = !status;
    const command = ready ?
      "gregale release traffic promote --app " + watch.app + " --release " + p.deployment_id +
        " --if-serving " + p.predecessor_deployment_id + " --verify-production" :
      ["pending", "unavailable"].includes(p.status) ?
        "gregale release traffic verify --app " + watch.app + " --attempt " + p.attempt_id : "";
    field("command").textContent = command;
    field("command").hidden = !command;
    field("review").hidden = !canReview || !!planID;
    field("review").textContent = "Prepare promotion";
    field("apply").hidden = !canReview || !planID;
    field("apply").textContent = approvalURL ? "Continue after approval" : "Promote to production";
    field("verify").hidden = !canVerify;
    field("approval").hidden = !ready || !approvalURL;
    if (!field("approval").hidden) field("approval").href = approvalURL;
    for (const name of ["review", "apply", "verify"]) field(name).disabled = busy;
  }

  function renderRollback(p, r, action, args) {
    const review = r.status === "review";
    const validOperation = isID(r.operation_id) && ["preparing", "ready", "blocked", "routing", "failed", "complete"].includes(r.status);
    root.hidden = r.failed_deployment_id !== p.deployment_id || r.target_deployment_id !== p.predecessor_deployment_id ||
      r.promotion_attempt_id !== p.attempt_id || r.path !== watch.probe_path ||
      !Number.isInteger(r.failed_http_status) || r.failed_http_status < 300 || r.failed_http_status > 599 ||
      (review ? p.traffic_percent !== 100 || !!r.operation_id : !validOperation);
    if (root.hidden) return;
    const canReview = review && action?.tool === rollbackTool && args?.app === watch.app &&
      args.promotion_attempt_id === p.attempt_id && !args.comparison_id && !args.restore_last_passing;
    root.querySelector("summary").textContent = review ? "Review rollback" : "Rollback status";
    field("target").textContent = "Failed GET " + r.path + " · HTTP " + r.failed_http_status + " from " + r.failed_deployment_id;
    field("traffic").textContent = review ? "Restore " + r.target_deployment_id + " to 100% production traffic" :
      "Routing " + r.status + " · " + r.target_deployment_id + " at " + r.traffic_percent + "% production traffic";
    const proof = r.verification;
    const verified = r.status === "complete" && proof?.status === "verified" &&
      proof.expected_deployment_id === r.target_deployment_id && proof.observed_deployment_id === r.target_deployment_id &&
      Number.isInteger(proof.http_status) && proof.http_status >= 200 && proof.http_status < 300;
    const status = message || (verified ? "Restored release verified · GET " + r.path + " · HTTP " + proof.http_status :
      r.status === "complete" ? (labels[proof?.status] || "Waiting for the restored release check") : "");
    field("status").textContent = status;
    field("status").hidden = !status;
    field("command").textContent = review ?
      "gregale release rollback --app " + watch.app + " --from-promotion " + p.attempt_id :
      "gregale release rollback status " + watch.app + " --operation " + r.operation_id + " --wait";
    field("command").hidden = false;
    field("review").hidden = !canReview || !!planID;
    field("review").textContent = "Prepare rollback";
    field("apply").hidden = !canReview || !planID;
    field("apply").textContent = approvalURL ? "Continue after approval" : "Roll back production";
    field("verify").hidden = true;
    field("approval").hidden = !review || !approvalURL;
    if (!field("approval").hidden) field("approval").href = approvalURL;
    for (const name of ["review", "apply"]) field(name).disabled = busy;
  }

  function update(next, serverTools) {
    const p = next?.promotion;
    const sameReview = !!p && !!watch?.promotion && next.id === watch.id &&
      p.deployment_id === watch.promotion.deployment_id && p.status === watch.promotion.status &&
      p.predecessor_deployment_id === watch.promotion.predecessor_deployment_id && p.attempt_id === watch.promotion.attempt_id &&
      p.rollback?.status === watch.promotion.rollback?.status && p.rollback?.operation_id === watch.promotion.rollback?.operation_id;
    if (!sameReview) {
      planID = approvalURL = message = "";
      root.open = !!p && (p.rollback ? p.rollback.status !== "review" : p.status !== "ready");
    }
    watch = next;
    tools = serverTools;
    render();
    updateInvestigation(next, serverTools);
    updateRepair(next, serverTools);
    updateSubmission(next, serverTools);
  }

  async function perform(kind) {
    if (busy || root.hidden || field(kind).hidden) return;
    const before = watch;
    const p = before.promotion;
    const r = p.rollback;
    const actionName = r ? "rollback" : "promotion";
    const ref = before.release_action;
    busy = true;
    render();
    try {
      const result = await (kind === "apply" ? call(r ? "gregale_apply_rollback" : "gregale_promote_deployment", {plan_id: planID}) :
        call(ref.tool, ref.arguments));
      if (watch?.id !== before.id || watch?.promotion?.status !== p.status ||
          watch?.promotion?.rollback?.status !== r?.status) return;
      const content = result?.structuredContent;
      const value = typeof content === "string" ? JSON.parse(content) : content;
      if (result?.isError) {
        if (kind === "apply" && value?.code === "approval_required" && isID(value.approval?.id)) {
          approvalURL = rebuildApprovalURL(value.approval, before, isID);
          message = "Approve the reviewed " + actionName + ", then continue with this plan.";
          return;
        }
        message = value?.message || "Could not confirm the " + actionName + ". Refresh the rebuild.";
        if (kind !== "review") await refresh();
        return;
      }
      if (kind === "review") {
        const matchesPlan = r ? value?.action === "rollback" && value.rollback_verify_path === r.path &&
          value.promotion_attempt_id === p.attempt_id && value.target_deployment_id === r.target_deployment_id &&
          value.expected_current_deployment_id === r.failed_deployment_id :
          value?.target_deployment_id === p.deployment_id && value.expected_current_deployment_id === p.predecessor_deployment_id &&
          value.verify_production === true;
        if (!isPlanID(value?.plan_id) || value.app !== before.app || value.scope !== "default" || !matchesPlan) {
          message = "The review did not match the selected rebuild.";
          return;
        }
        planID = value.plan_id;
        message = r ? "Rollback reviewed. Confirm to restore traffic to the recorded predecessor." :
          "Promotion reviewed. Confirm to send production traffic to this candidate.";
      } else {
        message = r ? "Reading rollback status…" : "Reading production status…";
        await refresh();
      }
    } catch {
      message = "Could not confirm the " + actionName + ". Refresh the rebuild.";
      if (kind !== "review") await refresh();
    } finally {
      busy = false;
      render();
    }
  }

  for (const name of ["review", "apply", "verify"]) field(name).addEventListener("click", () => perform(name));
  field("approval").addEventListener("click", openLink);
  return update;
}

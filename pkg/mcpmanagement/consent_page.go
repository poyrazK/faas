package mcpmanagement

import (
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// consentCapabilityChoices are the optional scopes chosen before sign-in.
// GitHub management requires an explicit selection on the Connect screen.
const consentCapabilityChoices = `<fieldset><legend>With write access, also allow (optional)</legend><label><input type="checkbox" name="capability" value="env:write" checked> Changing non-secret configuration and restoring configuration revisions</label><br><label><input type="checkbox" name="capability" value="secrets:request" checked> Asking you to enter secrets on a Gregale page; the agent cannot read their values through Gregale, but code it deploys can</label><br><label><input type="checkbox" name="capability" value="storage:manage" checked> Creating object storage buckets and binding them to apps</label><br><label><input type="checkbox" name="capability" value="postgres:manage" checked> Creating managed PostgreSQL databases and binding them to apps (billed)</label><br><label><input type="checkbox" name="capability" value="github:manage"> Managing GitHub repository bindings and deployment policies</label></fieldset>`

// connectionLifetime states how long an approved connection lasts: a browser
// sign-in's slides while used (ADR-20261028205920), a pasted key's does not.
func connectionLifetime(renewable bool) string {
	if renewable {
		return "The connection stays while your agent uses it: it ends after a week unused, and 30 days after you approve at the latest."
	}
	return "The connection lasts at most eight hours."
}

// consentPage renders the bridge's authorization page. It escapes every value
// with html.EscapeString instead of executing an html/template: template
// execution reaches reflect.Value.MethodByName, which makes the linker keep
// every exported method of every type converted to an interface in each
// daemon that links this package (docs/adr/20261020160744-daemon-blast-radius.md).
// Every URL it writes is server-built or checked first (startNativeLogin
// accepts only https or loopback http login URLs).
func consentPage(v consentView) string {
	e := html.EscapeString
	var b strings.Builder
	w := func(parts ...string) {
		for _, part := range parts {
			b.WriteString(part)
		}
	}
	hidden := `<input type="hidden" name="request_id" value="` + e(v.RequestID) + `"><input type="hidden" name="csrf" value="` + e(v.CSRF) + `">`
	w(consentDocumentStart("Connect to Gregale", ""), `<p class="steps">Sign in &rarr; Review access &rarr; Return to your agent</p><h1>Connect to Gregale</h1><p>Client: <strong>`, e(v.Client), `</strong></p>`)
	w(`<p class="fine">Complete sign-in and access review within `, strconv.Itoa(int(api.MCPBrowserAuthorizationTTL/time.Minute)), ` minutes of starting this connection.</p>`)
	if v.Account == "" && v.LoginURL == "" {
		w(`<details><summary>Tools and optional access</summary><p class="fine">Core tools cover apps, deployments, logs and health. Choosing more tools does not grant extra permissions.</p><label>Agent tools <select name="toolsets" form="gregale-connect">`)
		coreLabel := "Core tools (default)"
		if v.OfferWrites {
			// An empty selection follows the access choice: deploy tools with
			// deploy access, core tools when inspecting.
			w(`<option value="" selected>Default for the access you choose</option>`)
			coreLabel = "Core tools"
		}
		for _, choice := range []struct{ value, label string }{{"core", coreLabel}, {"core,release,provision,operate", "Deploy and operate"}, {"core,diagnose,operate", "Diagnose and recover"}, {"core,build-tools,registry", "Build and publish tools"}, {"core,registry", "Discover approved tools"}, {"core,registry,invoke", "Use approved tools"}, {"core,sandbox", "Run code in sandboxes"}, {"all", "All available tools"}} {
			if _, err := connectionToolsets(choice.value, v.MaximumToolsets); err == nil {
				w(`<option value="`, e(choice.value), `">`, e(choice.label), `</option>`)
			}
		}
		w(`</select></label>`)
		if v.Native {
			w(`<label><input type="checkbox" name="capability" value="usage:read" form="gregale-connect" checked> Read usage and billing costs</label>`)
		}
		if v.Native && v.OfferSandboxes {
			// Unticked: sandboxes stay opt-in, like the sandbox toolset
			// (ADR-20261208082038 amendments 1 and 2).
			w(`<label><input type="checkbox" name="capability" value="sandboxes:write" form="gregale-connect"> Start sandboxes to run code, billed by use, even without deploy access</label>`)
		}
		w(`</details>`)
	}
	if v.ClientHost != "" {
		w(`<p>Published by <strong>`, e(v.ClientHost), `</strong></p>`)
	}
	w(`<details><summary>Connection details</summary><dl><dt>Return address</dt><dd>`, e(v.Redirect), `</dd><dt>Gregale server</dt><dd>`, e(v.APIBase), "</dd></dl></details>\n")
	switch {
	case v.Account != "":
		w(`<p>Account: <strong>`, e(v.Account), `</strong></p>`)
		if v.Org != "" {
			w(`<p>Acting in the organization <strong>`, e(v.Org), `</strong>, within your role there.</p>`)
		}
		if len(v.Projects) > 0 {
			w(`<p>Limited to the projects <strong>`, e(strings.Join(v.Projects, ", ")), `</strong>; other apps are out of reach.</p>`)
		}
		w(`<p>This client can inspect apps, deployments, logs, metrics, health and routes in this account. App logs may contain private data.</p>`)
		if len(v.Capabilities) > 0 {
			w(`<p>Additional permissions:</p><ul>`)
			for _, capability := range v.Capabilities {
				w(`<li>`, e(capability), `</li>`)
			}
			w(`</ul>`)
		}
		w("\n", `<form id="gregale-connect" method="post" action="`, e(v.ConsentAction), `">`, hidden, "\n")
		if v.Writes {
			w(`<p><label><input type="checkbox" name="allow_writes" value="yes" required checked> Also allow reviewed deployments, production promotion, checked rollback, restarts, scaling, and domain/cron changes. These actions can change traffic and incur costs.</label></p>`)
		}
		if v.Publishing {
			w(`<p><label><input type="checkbox" name="allow_tool_publishing" value="yes" required checked> Allow reviewed source builds, behavioral tool fixtures and publication with production promotion. Fixtures can change external data and incur costs. Requires all apps and default-environment writes below; invocation remains separately granted.</label></p>`)
		}
		if v.PrivateInvocations {
			w(`<p><label><input type="checkbox" name="allow_private_tool_invocation" value="yes" required checked> Allow private tool calls using credentials the owner explicitly binds to this connection. Credentials stay with Gregale; calls can change external data and incur costs.</label></p>`)
		}
		if v.Invocations {
			w(`<p><label><input type="checkbox" name="allow_tool_invocation" value="yes" required checked> Allow calls to open published tools that the owner explicitly grants to this connection. Calls can change external data and incur compute costs.</label></p>`)
		}
		if v.Sandboxes {
			w(`<p class="fine">Sandboxes belong to the account: the agent can start them only with access to all apps`)
			if v.Org != "" {
				w(` in your personal account; in an organization it cannot`)
			}
			w(`.</p>`)
		}
		w("\n", `<fieldset><legend>Apps this agent may access</legend><label><input type="radio" name="app_access" value="all" required checked> All apps in this account, including future apps</label><br><label><input type="radio" name="app_access" value="selected" required> Only selected apps</label>`)
		for _, app := range v.Apps {
			w(`<p><label><input type="checkbox" name="apps" value="`, e(app.Slug), `"> `, e(app.Slug), `</label></p>`)
		}
		w(`</fieldset>`, "\n", `<fieldset><legend>App diagnostics (optional)</legend><p>Allow retained request status, routes, timing, performance evidence, retained wake observations, trace-correlated invocation lifecycle metadata, sampled CPU profile function labels and collection/attribution summaries, and scheduler residency causes across all environments of each selected app. This may contain private application data. Future apps are excluded. Native plan and retention limits still apply. This does not grant environment, log or write access.</p>`)
		// Ticked up to the number of selections one consent accepts.
		ticked := ""
		if len(v.Apps) <= maxOAuthEntries {
			ticked = " checked"
		}
		for _, app := range v.Apps {
			w(`<p><label><input type="checkbox" name="request_read_apps" value="`, e(app.Slug), `"`, ticked, `> Read app diagnostics for `, e(app.Slug), `</label></p>`)
		}
		w(`</fieldset>`, "\n")
		if v.Writes {
			w(`<fieldset><legend>Regression triage (optional)</legend><p>Allow reviewed acknowledge, dismiss, resolve and reopen actions for selected apps. Select diagnostic read access above and write access to each target environment below. These actions update triage metadata.</p>`)
			for _, app := range v.Apps {
				w(`<p><label><input type="checkbox" name="regression_write_apps" value="`, e(app.Slug), `"`, ticked, `> Triage regressions for `, e(app.Slug), `</label></p>`)
			}
			w(`</fieldset>`)
		}
		w("\n", `<fieldset><legend>Environment access</legend><p>Default app inspection is included. Named environments require separate consent for the selected apps.</p>`)
		if v.Writes {
			// Preselected: write access to no environment could not deploy
			// at all (ADR-20261028205920 amendment 1).
			w(`<p><label><input type="checkbox" name="default_write" value="yes" checked> Allow writes to the default environment</label></p>`)
		}
		for _, env := range v.Environments {
			value := e(env.Project) + "/" + e(env.Environment)
			name := e(env.Project) + " / " + e(env.Environment)
			w(`<p><label><input type="checkbox" name="environments" value="`, value, `" checked> Read `, name, `</label>`)
			if v.Writes {
				w(` <label><input type="checkbox" name="environment_writes" value="`, value, `" checked> Write `, name, `</label>`)
			}
			w(`</p>`)
		}
		w(`</fieldset>`, "\n", `<p>Environment promotions affect every project workload and require consent for all of them. Protected targets still need a human-issued Gregale approval. `, connectionLifetime(v.Native), ` Revoke it through your client or revoke its credential in Gregale.</p>`, "\n",
			`<button name="decision" value="approve" type="submit">Connect this account</button> <button name="decision" value="deny" type="submit" formnovalidate>Cancel</button></form>`)
	case v.Native && v.SameTab && v.LoginURL == "":
		// The hosted bridge sends the browser to sign-in and back here.
		w(`<p>Continue to Gregale to sign in, or to create an account with GitHub, Google or email. You come back here to review the agent's access.</p>`, "\n")
		w("\n", `<form id="gregale-connect" method="post" action="`, e(v.ConsentAction), `">`, hidden)
		if v.OfferWrites {
			w(consentAccessChoice)
		}
		if v.Writes || v.OfferWrites {
			w(consentCapabilityChoices)
		}
		w(`<button name="decision" value="start-login" type="submit">Continue to Gregale</button><button name="decision" value="deny" type="submit">Cancel</button></form>`)
	case v.Native:
		w(`<p>Sign in to Gregale to choose your account. Then return here to review the agent's access.</p>`, "\n")
		if v.LoginURL != "" {
			target := ` target="_blank" rel="noopener noreferrer"`
			if v.SameTab {
				target = ""
			}
			w(`<p><a class="button" href="`, e(v.LoginURL), `"`, target, `>Sign in to Gregale</a></p>`)
		}
		w("\n", `<form id="gregale-connect" method="post" action="`, e(v.ConsentAction), `">`, hidden)
		if v.OfferWrites && v.LoginURL == "" {
			w(consentAccessChoice)
		}
		if (v.Writes || v.OfferWrites) && v.LoginURL == "" {
			w(consentCapabilityChoices)
		}
		decision, label := "start-login", "Start Gregale sign-in"
		if v.LoginURL != "" {
			decision, label = "check-login", "I authorized in Gregale; review account"
		}
		w(`<button name="decision" value="`, decision, `" type="submit">`, label, `</button><button name="decision" value="deny" type="submit">Cancel</button></form>`)
	default:
		w(`<p>Enter a Gregale API key for the account you want to connect. Use a dedicated key with the smallest needed API scopes. The next screen identifies the account before you approve access.</p>`, "\n",
			`<form id="gregale-connect" method="post" action="`, e(v.ConsentAction), `" autocomplete="off">`, hidden, "\n",
			`<p><label>Gregale API key <input name="api_key" type="password" required autocomplete="off" maxlength="4096"></label></p>`, "\n",
			`<button name="decision" value="verify" type="submit">Review account</button> <button name="decision" value="deny" type="submit" formnovalidate>Cancel</button></form>`)
	}
	w("\n</main></body></html>")
	return b.String()
}

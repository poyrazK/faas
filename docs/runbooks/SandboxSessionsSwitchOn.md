# Sandbox sessions: switch-on

Turns on sandbox sessions (ADR-20261027090013) on a fleet that already runs
agent runs, or alongside them. A session runs in a Firecracker microVM on an
agent-pool compute node. agentd on the control plane drives it through
schedd, and gatewayd-internal on the node serves its data plane
(`/v1/sandboxes/{id}/exec`, files, file links, TCP).

Sessions stay dark until the internal `agents` capability flag is released to
an account. Every switch below is safe to set before that.

Production state on 2026-12-05: on, agent pool `bhs-3`, flag released to one
internal account. Persisted workspaces, previews, public TCP ports and
desktops are still off. Desktops (with request_help) switched on with
rc.409 and passed section 6 on 2026-12-18, still for the one internal
account.

## 0. Prerequisites

- **Release:** the fleet runs a release whose `gregalectl` knows the `agentd`
  PKI feature and whose schedd admits `agentd.faas`.
- **Agent base on the pool node:** imaged pins the agent base by digest:

  ```ini
  # /etc/systemd/system/faas-imaged.service.d/60-agents.conf
  [Service]
  Environment=FAAS_AGENT_BASE_REF=ghcr.io/poyrazk/agent-base@sha256:<digest>
  ```

  Take the digest from the `agent-base:ci-<sha>` tag the images workflow
  published for the release's commit. A new digest restages the base on the
  next imaged start. An unchanged ref is reused even when imaged's staging
  rules changed, so a base-staging change ships with an image change
  (see the `LABEL dev.gregale.base.setuid` comment in
  `images/agent-base.Dockerfile`).

## 1. vmmd and schedd on each compute node

`node_join` renders both on every compute node from
`group_vars/compute_nodes/vmmd_sandbox_density.yml`; a rollout's drained
restart applies them:

- `vmmd_agent_runs: true` sets `FAAS_VMMD_AGENT_RUNS=1` in vmmd's
  `zz-faas-sandbox-density.conf`;
- `schedd_sandbox_measured_charge: true` sets
  `FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE=1` in schedd's
  `zz-faas-sandbox-charge.conf`, so the node publishes each VM's charge for
  the control plane's schedd (ADR-20261205174347 amendment 1).

Never restart vmmd with a plain `systemctl restart`: on hosts without
adoption, that quarantines the node's running VMs. A hand
`60-agents.conf` from before these vars can be deleted once the node runs a
release that renders them.

## 2. schedd on the control plane

`roles/control_plane_service` renders schedd's
`60-faas-schedd-agents.conf` from the control-plane vars (production's are
in `group_vars/control_plane/agent_runs.yml`):

```yaml
faas_schedd_agent_runs: true
faas_schedd_agent_run_nodes: [bhs-3.faas, bhs-2.faas]   # schedd node names
faas_schedd_sandboxes: true
faas_schedd_sandbox_measured_charge: true
faas_schedd_sandbox_ephemeral_detach: false
```

List a node only once it runs a release with `vmmd_agent_runs` on: an
older vmmd refuses the session. Turn measured charge on only once every
listed node publishes its charges (step 1); until then sessions are
charged `ram_mb` + 8 MB once their start grace ends.

Converge only this role; it restarts schedd when the drop-in changes:

```bash
ansible-playbook -i deploy/ansible/.generated/inventory/hosts.ini deploy/ansible/bootstrap.yml \
  --limit control_plane -e '{"faas_cp_converge_roles": ["control_plane_service"]}'
```

With `faas_schedd_agent_runs` on, the role deletes the 2026-12-04 hand
drop-in `/etc/systemd/system/faas-schedd.service.d/60-agents.conf`, and
refuses to while that file sets anything the managed drop-in does not render
(move such settings, e.g. `FAAS_SCHEDD_AGENT_STEPS`, to their own drop-in
first). Names that are not compute nodes of the converged inventory are dropped.
Off, or with none of the listed nodes in the inventory, it renders nothing and
leaves a hand drop-in alone.

## 3. agentd on the control plane

`roles/agentd_service` owns agentd. Set these in the control-plane host vars:

```yaml
faas_agentd_managed: true
# DATABASE_URL: a local-socket URL with peer authentication carries no
# secret, so it can live in group_vars; any other URL goes in a
# controller-local file (faas_agentd_env_src). Set exactly one.
faas_agentd_database_url: "postgres:///faas?host=/run/postgresql&user=faas_shared"
faas_agentd_sandboxes: true
# Optional: sessions this replica holds at once, 1-1000 (default 64). Size it
# to the sandbox nodes' memory (ADR-20261205174347 §3).
# faas_agentd_sandbox_concurrency: 500
# faas_agentd_schedd_target comes from `make manifest-ansible` (the same
# tcp:// schedd target meterd uses); set it by hand only without the generator.
```

agentd runs as the `faas` OS user, which `pg_ident` maps to `faas_shared`
(ADR-20261023104734 amendment). It needs no database role of its own.

Converge only this role:

```bash
ansible-playbook -i deploy/ansible/.generated/inventory/hosts.ini deploy/ansible/bootstrap.yml \
  --limit control_plane -e '{"faas_cp_converge_roles": ["agentd_service"]}'
```

For a `tcp://` target, the role:

- issues `/etc/faas/tls/agentd/schedd-client.{crt,key}` (CN `agentd.faas`) from
  the host's CA;
- makes the key `0440 root:faas`;
- points agentd at it.

`pki_renew.yml` renews it.

Production's values are in `group_vars/control_plane/agentd.yml` (managed only
when `faas_environment` is `production`), so a release's control-plane
converge runs this role.

**From the 2026-12-04 hand setup:** the role retires these drop-ins itself,
and refuses while one sets anything it does not render
(`roles/_shared/tasks/retire_hand_dropin.yml`):

- `55-faas-agentd-db.conf`: the role's `agentd.env` replaces it;
- `56-faas-agentd-schedd.conf`, which lent agentd meterd's leaf: retired only
  for a `tcp://` target, once agentd has its own;
- `60-sandboxes.conf`, `61-sandbox-concurrency.conf`,
  `62-sandbox-workspaces.conf`: `50-faas-agentd.conf` renders them.

apid's hand `60-sandbox-web.conf` and `60-sandbox-browser.conf` go the same
way: `control_plane_service` renders `FAAS_SANDBOX_WEB_NETWORK` and the
`FAAS_SANDBOX_BROWSER*` switches into `zz-faas-environment.conf` from
`faas_sandbox_web_network` and `faas_sandbox_browser*`, and
`FAAS_SANDBOX_EGRESS_POLICY` (web-mode domain policies) from
`faas_sandbox_egress_policy`, which needs web mode on;
`FAAS_SANDBOX_EGRESS_ADDRESS_RULES` (port and IPv4 range rules, needs
policies on) from `faas_sandbox_egress_address_rules`;
`FAAS_SANDBOX_EGRESS_UDP_RULES` (UDP to a listed address, needs address rules
on; only after every vmmd runs a release with ADR-20261226104500 and the
sessions started before it have ended) from `faas_sandbox_egress_udp_rules`;
`FAAS_SANDBOX_TRAFFIC_LOG` (sessions' traffic logs, on agentd and apid; only
after agentproxyd, vmmd, schedd and agentd run a release with
ADR-20261228185458) from `faas_sandbox_traffic_log`;
`FAAS_SANDBOX_EGRESS_IPV6` (IPv6 ranges in those rules, once the compute
nodes have manifest `egress.tenant_ipv6`) from `faas_sandbox_egress_ipv6`; and
`FAAS_SANDBOX_NETWORK_UPDATE` (change a live session's network, needs web
mode) from `faas_sandbox_network_update`; and `FAAS_SANDBOX_EGRESS_PROXIES`
(customer egress proxies, needs web mode and the agent egress gateway on
every agent-pool node) from `faas_sandbox_egress_proxies`
(`group_vars/control_plane/sandbox_sessions.yml`). The converge removes the
2026-12-20 hand drop-in (`zzz-sandbox-egress-proxies.conf`, which would
override the rendered value) and restarts apid, so the variable alone decides
whether proxies are on. With browser sessions on,
`FAAS_SANDBOX_BROWSER_FORM_ACTIONS`, `FAAS_SANDBOX_BROWSER_REQUEST_RULES`,
`FAAS_SANDBOX_BROWSER_LIVE` (live view and takeover links; the converge
removes the 2026-12-21 hand drop-in `zzz-sandbox-browser-live.conf`) and
`FAAS_SANDBOX_BROWSER_EXTRACT` come from `faas_sandbox_browser_form_actions`,
`faas_sandbox_browser_request_rules`, `faas_sandbox_browser_live` and
`faas_sandbox_browser_extract`; the
last also turns on outboundd's extraction worker
(`98-faas-outboundd-sandbox-extract.conf`, `FAAS_OUTBOUNDD_SANDBOX_EXTRACT`).
Turn each on only once every compute node runs a release that carries it
(its vmmd and the agent base image that release pins): the converge does not
check, and control-plane roles converge before the nodes. Form actions and
extract are in rc.406; request rules first ship in rc.408. `TestSandboxBrowserFeatures` (tests/journeys)
checks form actions and request rules on the deployment.

### Browser help requests

`faas_sandbox_browser_help` renders apid's `FAAS_SANDBOX_BROWSER_HELP`
(ADR-20261202083459 amendment 1): a browser agent's `request_help`. Turn it
on only once vmmd on every compute node, agentd and meterd run a release that
carries it, and the live view (`FAAS_SANDBOX_BROWSER_LIVE`) is on. An older
meterd would send the request as a CAPTCHA alert. Check it on a browser
session of your own account:

```
gregale sandbox browser action run <id> request_help --reason other
```

The account's email names the session and `gregale sandbox browser watch <id>
--control`. `sandbox_browser_help_requests_total{reason="other"}` goes up by
one.

### Browser typed credentials

`faas_sandbox_browser_type_secret` renders apid's
`FAAS_SANDBOX_BROWSER_TYPE_SECRET` (ADR-20261202083459 amendment 2): a browser
agent's `type_secret`. It renders on only with `faas_sandbox_credentials`.
Turn it on only once agentd and vmmd on every compute node run a release that
carries it and `imaged agent base ready` names the new agent-base image; a
session on an older image fails the action. Check it on your own account with
a test site and a test value:

```
export CRM_TEST=<test value>
gregale sandbox session create --browser --type-credential-value login=CRM_TEST@<site>
gregale sandbox browser action run <id> navigate --url https://<site>/login
gregale sandbox browser action run <id> type_secret --selector 'input[type=password]' --name login
```

The result names the credential and the site, the screenshot shows dots, and
the value is in no result. The same action on another site is refused.

### Shared static egress pool

`faas_sandbox_static_egress` (`group_vars/control_plane/sandbox_sessions.yml`)
renders apid's `FAAS_SANDBOX_STATIC_EGRESS` (ADR-20261220090000, needs web
mode). Turn it on only once schedd on every node and agentd run rc.416 or
later: an older one drops the field and places the session on any node.

The switch alone serves no session, because the pool starts empty. After the
converge, add each agent-pool node's own public IPv4 address:

```
gregalectl static-egress-ips set --ip <address> --node <node> --kind sandbox_pool
gregalectl static-egress-ips list
```

First check, on the node, that its sessions leave from that address:

```
sudo ip netns exec faas-agentgw curl -4 -sS https://1.1.1.1/cdn-cgi/trace | grep ^ip=
```

A node with tenant IPv6 (manifest `egress.tenant_ipv6`) also gives its
sessions IPv6, so add its IPv6 address the same way (`--ip <IPv6 address>`,
once apid runs a release with migration `20261224120926100`). Without that
row, a session's IPv6 traffic leaves from an address customers cannot find.
Read the address on the node:

```
sudo ip netns exec faas-agentgw curl -6 -sS --resolve 'one.one.one.one:443:[2606:4700:4700::1111]' https://one.one.one.one/cdn-cgi/trace | grep ^ip=
```

Customers copy the published list (`GET /v1/sandbox-egress-addresses`) into
their allowlists, so treat an address as permanent once it is added. Then
start a web session with `network.static_egress` set to `shared` and check
that its egress address is on the list. Dedicated addresses
(`FAAS_SANDBOX_DEDICATED_EGRESS`) are not offered and have no variable.

### Previews

`faas_sandbox_previews` (`group_vars/control_plane/sandbox_sessions.yml` for
apid, `group_vars/compute_nodes/sandbox_previews.yml` for every compute
node's gatewayd-internal; keep them equal) sets `FAAS_SANDBOX_PREVIEW_DOMAIN`.
The domain is the deployment's apps domain (`gatewayd_apps_domain`,
`gregale.app` in production, owner 2026-12-15) unless
`faas_sandbox_preview_domain` names another. A preview is
`https://<port>-<sandbox id>.<domain>`: Caddy's `*.gregale.app` site and its
Cloudflare origin certificate serve it, gatewayd-public hands it to any
compute node, and gatewayd-internal routes hosts of exactly that form to the
session's node ahead of app routing. A different domain needs its own
wildcard DNS record, edge certificate and Caddy site first.

Verify: create a session with `"ports": [3000]`, run
`python3 -m http.server 3000` in the background, then fetch the port's `url`:
without its preview token it answers 404; with
`?gregale_preview_token=<token>` it sets a host-only cookie and redirects
(303) to the same URL, which then answers the directory listing.

#### Previews on customers' own domains

ADR-20261225220552. Order matters: nothing below is served by an older gateway.

1. Release to gatewayd-public, every gatewayd-internal, edgednsd and apid. The
   control plane needs `faas_custom_domain_tls` and edgednsd's certificate
   (`faas_edgednsd_certificate_names`) on already.
2. Create the `preview-tls` seal domain (docs/runbooks/seal-domain-key-escrow.md
   §4: mode `init`, domain `preview_tls`, then set
   `SEAL_DOMAIN_PREVIEW_TLS_AGE_RECIPIENT`).
3. Set `faas_sandbox_preview_challenge_zone` to a name in edgednsd's
   certificate zone that nothing else uses, such as `acme.gregale.dev`, and
   roll out. edgednsd logs `sandbox preview certificates on` and
   gatewayd-public the same. **Never change the name later**: every customer's
   `_acme-challenge` record points below it.
4. Set `faas_sandbox_preview_domains: true` and roll out. It opens the API and
   adds `get_certificate` to Caddy's customer site.
5. Run `TestSandboxPreviewDomains` with a domain you own.

Turning the switch off refuses new domains and removes the certificate URL
from Caddy, so custom preview addresses stop completing TLS. Platform
addresses are not affected. Failed orders: `journalctl -u faas-edgednsd | grep
"sandbox preview"`; the customer sees the same reason in the domain's
`certificate_error`.

#### Named network policies

`faas_sandbox_network_policies` renders apid's `FAAS_SANDBOX_NETWORK_POLICIES`
(ADR-20261230143000): `gregale sandbox network policy` and `network.policy` on
web sessions. Turn it on only once every apid runs a release that has it, and
with `faas_sandbox_egress_policy` and `faas_sandbox_network_update` on. The
nodes need nothing.

Verify with `TestSandboxNetworkPolicy` (`scripts/e2e-journeys.sh --tier full
--run '^TestSandboxNetworkPolicy$'`). Sessions that have not taken an edited
policy yet, which should be none within seconds:

```
SELECT s.id, s.state, s.network_policy_revision, p.revision FROM sandbox_sessions s
  JOIN sandbox_network_policies p ON p.id = s.network_policy_id
 WHERE s.state NOT IN ('closed', 'expired', 'failed') AND s.network_policy_revision < p.revision;
```

Turning the switch off stops new use and the sweep. Sessions keep their policy
and rules, and can still change their own rules and credentials within it.

#### IP allowlists on ports

`faas_sandbox_preview_allowlist` renders apid's
`FAAS_SANDBOX_PREVIEW_ALLOWLIST` (ADR-20261224140700): a port's `allowed_ips`
and the account's list (`gregale sandbox preview policy`).
Turn it on only once gatewayd-public and every compute node's
gatewayd-internal run a release that enforces the list. **An older gateway
ignores it and serves the port to anyone**, so before rolling a gateway back
past that release, turn the switch off and check for stored lists:

```
SELECT count(*) FROM sandbox_ports p JOIN sandbox_sessions s ON s.id = p.sandbox_id
 WHERE cardinality(p.allowed_ips) > 0 AND s.state NOT IN ('closed', 'expired', 'failed');
SELECT count(*) FROM sandbox_preview_policies WHERE cardinality(allowed_ips) > 0;
```

Turning the switch off stops new lists; the gateways keep enforcing stored
ones. Verify with a public port: expose it with `"allowed_ips"` set to your
own address and fetch its `url` (200), then expose it again with
`["192.0.2.1"]`, which nobody has. Within 5 seconds the same URL answers 404.
A client with IPv6 arrives over IPv6, so use both of your addresses.

## 4. Release to an account

Release the `agents` capability flag to the account, the same way as any
internal-maturity flag.

## 5. Verify

- `journalctl -u faas-agentd` shows `agentd: running sandbox sessions`, and
  no schedd TLS or `CN mismatch` errors.
- With a key that has `deploy:write` on a released account:

  ```bash
  curl -s -X POST https://api.gregale.dev/v1/sandboxes -H "Authorization: Bearer $KEY" \
    -H 'content-type: application/json' -d '{"preset":"codex"}'
  ```

  The session reaches `ready` in a few seconds. Then, with the session's
  token on `/v1/sandboxes/{id}/exec`:
  - `id -u` answers `1000`;
  - `sudo -n id -u` answers `0`;
  - a `background: true` command reports `running:false` and `exit_code:0`
    once done.

  `DELETE /v1/sandboxes/{id}` answers 200.
- The black-box journey `TestSandboxes` (`tests/journeys`,
  `scripts/e2e-journeys.sh`) passes against the deployment.

## 6. Desktops

`faas_sandbox_desktop` in `group_vars/control_plane/sandbox_presets.yml` (Pro
and Scale; needs `faas_sandbox_previews`, since the live view is a preview).
Every compute node's imaged stages the desktop base from
`imaged_sandbox_desktop_base_ref` (`group_vars/compute_nodes/agent_base.yml`)
at its next join. Before the switch, check each agent-run node:
`journalctl -u faas-imaged` logs `imaged agent base ready` twice (the agent
and the desktop base) after its last start, or `imaged: a sandbox base is
staged` with `base=desktop` when a first attempt failed and a retry staged
it. Then turn the switch on and converge the control plane: schedd gets
`FAAS_SCHEDD_SANDBOX_BASES=desktop` and `FAAS_SCHEDD_SANDBOX_BASE_NODES` (the
agent-run nodes), and apid `FAAS_SANDBOX_DESKTOP_BASE=1`,
`FAAS_AGENT_DESKTOP_HELP` and `FAAS_AGENT_DESKTOP_TYPE_SECRET`
(`faas_agent_desktop_help`, `faas_agent_desktop_type_secret`; ADR-20261124075005
amendment 27). Typed credentials are brokered credentials, so
`FAAS_AGENT_DESKTOP_TYPE_SECRET` renders on only with `faas_sandbox_credentials`
(section 8).

Verify on the released account:

- `{"preset":"desktop"}` reaches `ready` (about 7 s on 2026-12-18).
  `gregale sandbox session exec <id> -- gregale-desktop screenshot` writes a
  PNG. The HTTP actions API takes only `desktop_request_help` and
  `desktop_type_secret` on a desktop session; other desktop actions come from
  the agent tools (`gregale_desktop`, the MCP `act` tool) and hosted runs.
- `GET /v1/sandboxes/{id}/ports/6080` (or `gregale sandbox session watch
  <id>`) returns the private noVNC live view with a preview token. With the
  token the page serves `Gregale desktop` and `/websockify` upgrades to an
  RFB 003.00x stream; without it the preview answers 404. The desktop live
  view is this preview, not `POST /v1/sandboxes/{id}/live`, which is the
  browser's (`FAAS_SANDBOX_BROWSER_LIVE`).
- `POST /v1/sandboxes/{id}/actions` with
  `{"kind":"desktop_request_help","reason":"other"}` finishes `done` with
  `asked: true`, a `sandbox_browser_challenges` row of kind `desktop_help`
  goes `sent`, and meterd logs `mail.resend.ok` for the help email. In the
  guest, `gregale-desktop help-status` prints the help state.
- With credentials on (section 8): create a desktop session with
  `{"preset":"desktop","credentials":[{"use":"type","name":"login","hosts":["<site>"],"value":"<test value>"}]}`,
  open a page on that site with a focused field, and send `type_secret` with
  the name `login`: the field gets the value, and the action result never
  carries it.

Off: set `faas_agent_desktop_help` / `faas_agent_desktop_type_secret` false
(or `faas_sandbox_desktop` false for all three) and converge the control
plane. Turning help off turns desktop runs (section 7) off too, since a run
asks a person through request_help. Open desktop sessions run to their idle timeout.

## 7. Desktop runs

Hosted computer-use runs (ADR-20261215080439): a desktop session works
toward a goal with the account's Anthropic (or OpenAI, ADR amendment 3) AI
gateway integration choosing each step. They need section 6 done and the desktop image with help status
(the `imaged_sandbox_desktop_base_ref` pin from main ea47699d38 or later, or
the release's own `release.sandbox_desktop_digest`) staged on the agent-run
nodes, and `faas_agent_desktop_help` on: a run asks a person through
request_help, which agentd sends itself, so every runs switch renders off
without it. The control-plane play converges apid before agentd, so turn them
on in two converges:

1. `faas_sandbox_desktop_run_workers: true`
   (`group_vars/control_plane/sandbox_presets.yml`). agentd gets
   `FAAS_AGENTD_SANDBOX_DESKTOP_RUNS=1` (tool calls and help waits) and
   outboundd `FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS=1`
   (`98-faas-outboundd-desktop-runs.conf`; the model turns). Converge, then
   check both drop-ins and that agentd and outboundd are active.
2. `faas_sandbox_desktop_runs: true`. apid gets `FAAS_SANDBOX_DESKTOP_RUNS=1`
   and serves `POST/GET /v1/sandboxes/{id}/runs`; before that it answers
   `sandbox_desktop_run_unavailable`.

Verify on the released account, which needs an Anthropic integration:

- On a ready desktop session, `POST /v1/sandboxes/{id}/runs` with `goal`,
  `integration_id` and `model` returns a run in `queued`. `GET
  /v1/sandboxes/{id}/runs/{run_id}?wait=30` moves it through `thinking` and
  `acting` to `succeeded` with a text result. The steps carry actions with
  screenshot links, and the usage counts calls and tokens.
- A run whose goal needs a person (a sign-in) reaches `waiting_for_person`
  and emails the account holder. Connecting to the live view and finishing
  the step lets it go on.
- `POST .../runs/{run_id}/cancel` ends a running one in `cancelled`, and a
  second run on a session with an active one is refused with
  `sandbox_desktop_run_active`.
- agentd's `sandbox_desktop_run_actions_total` counts the actions.

Off: `faas_sandbox_desktop_runs: false` closes the routes at the next
converge; then `faas_sandbox_desktop_run_workers: false` stops the workers.

### Step grouping

`faas_sandbox_desktop_run_steps: true` (ADR-20261215080439 amendment 1)
renders `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS=1` in `50-faas-agentd.conf`,
and only while `FAAS_AGENTD_SANDBOX_DESKTOP_RUNS` is on. agentd then runs a
turn's consecutive clicks, typing and keys as one `desktop_steps` action and
answers a turn that ends with an action with the screen after it.

Converge only while no run is mid-turn. A group's idempotency key
(`run:<id>:<step>:g<n>`) differs from a single block's (`…:<n>`), so a turn
whose block acted before the old agentd saved its result would act again
after the restart (a second click or a repeated text). Before the converge,
on the control plane:

```sql
SELECT id, state FROM sandbox_desktop_runs
WHERE state NOT IN ('succeeded', 'failed', 'cancelled');
```

It must return no rows (cancel any with `gregale sandbox desktop runs cancel`),
and start no run until agentd has restarted. The same holds for turning the
switch off.

It needs a
release with #9034 (runs ask vmmd for their screenshots), so check after the
converge that:

- agentd's drop-in has the switch on and agentd restarted active.
- A run whose model types and presses keys in one turn shows one
  `desktop_steps` action for them (`GET /v1/sandboxes/{id}/actions`) and every
  block's tool result in the run's step; a turn ending in a click has an image
  on its last block.

Off: `faas_sandbox_desktop_run_steps: false`; runs go back to one action per
block at the next converge.

#### Waits inside a group

`faas_sandbox_desktop_run_wait_steps: true` (ADR-20261215080439 amendment 5)
renders `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_WAIT_STEPS=1` while grouping is on. A
`wait` between two actions is then a step of their `desktop_steps` action.
Before the switch, every agent-run node's vmmd must run a release that has the
step: an older vmmd refuses the action, so the turn's first block fails with
"step N is not one of the step kinds". Converge while no run is mid-turn, with
the query above; the same holds for turning it off. Check that a run whose
model waits between a click and typing shows one `desktop_steps` action whose
steps include `desktop_wait`.

#### A shorter wait before the screenshot

`faas_sandbox_desktop_run_quiet_waits: true` (ADR-20261215080439 amendment 11)
renders `FAAS_AGENTD_SANDBOX_DESKTOP_RUN_QUIET_WAITS=1` while waits are steps.
A `wait` that ends a group then ends once the screen has held still, after
0.8 s at least. It is safe to switch at any time: a turn already
recorded runs as it was recorded, and an older schedd, vmmd or
desktop image waits the whole time. It takes effect on a node once schedd,
the node's vmmd and its desktop image have the release, and only on desktops
started from that image. Check that a run's last `desktop_wait` step has
`until_quiet` and that its `desktop_steps` action took less than its waits
together. Off: `faas_sandbox_desktop_run_quiet_waits: false`.

### Files from a run

`faas_sandbox_desktop_run_files: true` (ADR-20261215080439 amendment 8)
renders apid's `FAAS_SANDBOX_DESKTOP_RUN_FILES=1`, and only while
`faas_sandbox_desktop_runs` is on. A run that opens its own desktop
(`POST /v1/desktop-runs`) then keeps what it saves in `/workspace/outputs`
for 7 days. Before the switch, agentd, outboundd and every agent-run node's
vmmd must run a release that has it: an older vmmd refuses the
`desktop_run_files` action, and the run ends with `files_error`. Runs that
were recorded before the switch keep no files, so a run may be mid-turn.

The switch also lets a run start with files (`snapshot_id`, amendment 9). An
older outboundd does not tell the model of them, so outboundd must have that
release too.

Check that:

- a run told to save a file lists it in `files`, and
  `gregale sandbox desktop runs download <sandbox-id> <run-id>` saves it after
  the desktop closed (`TestSandboxDesktopRuns/one_call_run_files` does both);
- no run stays `acting` with `ending` set:
  `SELECT id, updated_at FROM sandbox_desktop_runs WHERE ending IS NOT NULL AND finished_at IS NULL;`
  returns only rows younger than a few minutes.

Off: `faas_sandbox_desktop_run_files: false`; new runs keep no files, and the
kept ones can still be downloaded until they expire.

### Batches and schedules of desktop runs

`faas_sandbox_desktop_batches: true` (ADR-20261215080439 amendment 10) renders
apid's `FAAS_SANDBOX_DESKTOP_BATCHES=1`, and only while
`faas_sandbox_desktop_runs` is on. It serves `/v1/desktop-run-batches` and
`/v1/desktop-run-schedules`, and has apid start their runs. Before the switch,
every apid must run a release that has it: an older one would start a desktop
row as a browser run, which fails. For the same reason, before rolling apid
back past that release, turn the switch off and check that nothing is left to
start:

`SELECT count(*) FROM sandbox_browser_run_batch_items i JOIN sandbox_browser_run_batches b ON b.id = i.batch_id WHERE b.kind = 'desktop' AND i.state = 'waiting';`
is 0, and so is
`SELECT count(*) FROM sandbox_browser_run_schedules WHERE kind = 'desktop' AND next_at IS NOT NULL;`
(pause or delete them first).

To check the switch, run `TestSandboxDesktopRuns/batch_with_files`. Turning it
off starts nothing more; runs that started go on. Customers can still read,
cancel and delete what they stored, and waiting runs end after a day.

## 8. Brokered credentials

`faas_sandbox_credentials` in `group_vars/control_plane/sandbox_sessions.yml`
renders apid's `FAAS_SANDBOX_CREDENTIALS` (ADR-20261208174206). Inline values
only: secret-group values also need `faas_sandbox_group_credentials_enabled`,
which gives apid its secretd leaf. Before the switch:

- every agent-run node runs `faas-agentproxyd` (`systemctl is-active
  faas-agentproxyd`) on a release with brokering (#8625, rc.409 and later);
- every agent-run node's vmmd sends sessions through the agent gateway:
  `systemctl show faas-vmmd -p Environment` has `FAAS_AGENT_EGRESS_GATEWAY=1`
  and `FAAS_AGENT_EGRESS_PROXY_URL` ([agent-egress-production-rollout.md](agent-egress-production-rollout.md)
  step 5). Without the gateway switch vmmd refuses every session with
  brokered credentials (`credential_broker_unsupported`), even though
  agentproxyd is running. A session with typed credentials only needs neither:
  vmmd types them itself;
- apid has `FAAS_FLEET_AGE_RECIPIENT_PATH`; vmmd opens with its host
  identities, as for sealed app secrets.

Verify on the released account, with a private HTTPS echo you control (one of
the account's apps that returns its request headers):

- Create a web session with
  `{"network":{"mode":"web"},"credentials":[{"env":"ECHO_TOKEN","hosts":["<echo host>"],"value":"<test value>"}]}`.
  `printenv ECHO_TOKEN` in the guest shows a `gregale_ph_` placeholder, never
  the value.
- `curl -H "Authorization: Bearer $ECHO_TOKEN" https://<echo host>/` succeeds
  and the echo shows the real value; the same request to another host carries
  the placeholder unchanged.
- A request to the echo's address with a different `Host` header is answered
  421.
- agentproxyd's log line for the connection says `brokered: true` and never
  carries the value or the placeholder.

Off: `faas_sandbox_credentials: false` and converge; apid refuses
`credentials` again (`sandbox_unsupported`). Running sessions keep theirs until
they end.

## 9. Sandbox jobs: steps and queue

`faas_sandbox_job_steps` and `faas_sandbox_job_queue` in
`group_vars/control_plane/sandbox_sessions.yml` render apid's
`FAAS_SANDBOX_JOB_STEPS` and `FAAS_SANDBOX_JOB_QUEUE` (ADR-20261206154100,
Rollout). The queue renders on only with steps. Before the switch:

- every apid, agentd and schedd replica runs a release with #8981 (rc.415 and
  later); older agentd replicas cannot honor queue holds;
- the #8981 migrations are applied (`sandbox_job_waiters`,
  `sandbox_job_definitions` and the rest exist).

Verify on the released account, after converging the control plane:

- `systemctl show faas-apid -p Environment` has both switches at `1`.
- Run the ADR's live check against the API with a test key and a small
  workspace snapshot: `GREGALE_JOB_TEST_URL`, `GREGALE_JOB_TEST_TOKEN`,
  `GREGALE_JOB_TEST_SNAPSHOT`, then
  `go test -run '^TestLiveSandboxJobSteps$' -count=1 ./pkg/apid/sandboxes`.
- Submit two jobs in one FIFO concurrency group: the second shows
  `queue.position` 1 while the first runs and starts after it ends
  (`queue.reason` `released`).

Off: set `faas_sandbox_job_queue: false` first and converge; existing waiters
still progress. Drain `sandbox_job_waiters` before rolling back agentd or apid.
Then `faas_sandbox_job_steps: false`; existing jobs run to completion. Drain
nonterminal jobs that use steps before rolling back to a single-command worker.

## 10. Sandbox pipelines

Pipelines run a stored workflow's sandbox stages as sandbox jobs
(ADR-20261206154100). Any schedd with workflow dispatch
(`FAAS_WORKFLOWS_ENABLED=1`, the control plane's and every compute node's) can
claim a stage. One without `FAAS_SANDBOX_JOB_PIPELINES=1` fails the stage at
once ("sandbox pipelines are unavailable for this workflow"); one with it
queues the stage in `sandbox_workflow_stages` for apid, and only an apid with
`FAAS_SANDBOX_JOB_PIPELINES=1` processes the queue. So schedd and apid share
one switch, `faas_sandbox_job_pipeline_workers`, in
`group_vars/control_plane/sandbox_sessions.yml` and
`group_vars/compute_nodes/sandbox_job_pipelines.yml` (keep the two in step).
It renders schedd's `zz-faas-sandbox-job-pipelines.conf` on the control plane
and each compute node, and apid's `FAAS_SANDBOX_JOB_PIPELINES` (only with
`faas_sandbox_job_steps`). Never leave schedd on with apid off: stages would
queue unprocessed until each run's sandbox step times out.

Before turning it on:

- every apid, agentd and schedd replica runs rc.415 or later (attempt
  accounting, archive limits), and steps are on (section 9);
- nothing is waiting: `SELECT count(*) FROM sandbox_workflow_stages` is 0 and
  no stored workflow has a sandbox step
  (`SELECT count(*) FROM stored_workflow_revisions WHERE definition::text LIKE '%"sandbox":%'`).
  Workflows with sandbox steps are accepted while the switch is off and fail
  at the step; any that exist will start running jobs once it is on;
- accounts that run pipelines have the agents capability, as for any sandbox
  job.

The release that carries the switch converges the control plane and the
compute nodes at different moments. While apid is still off and a converged
schedd is on, stages wait in the queue and apid takes them when it restarts;
while a compute node's schedd is still off, a stage it claims fails at once.

Verify on the released account: every `systemctl show faas-schedd -p
Environment` and apid's show `FAAS_SANDBOX_JOB_PIPELINES=1`;
`POST /v1/sandbox-pipelines/check` with the app's ID and its stored workflow
plans the pipeline without starting anything; then run the workflow and watch
its sandbox stage become a job that ends `succeeded` and hands its result to
the next step.

Daily policies are written by customers (`on_exceeded`: `reject` or `warn`).
A policy created mid-day counts only from its creation, so advise `warn` until
the next UTC reset.

Off: first stop the runs that reach sandbox steps. Disable or delete the
stored workflows that have them (their schedules and event triggers keep
firing otherwise) and let active runs end. When `sandbox_workflow_stages` is
empty, set `faas_sandbox_job_pipeline_workers: false` in both group_vars files
and converge; schedd then fails any sandbox step at once instead of queueing
it.

## 11. Sandbox job secrets

A sandbox job can name a sandbox-only credential, `PROJECT/ENVIRONMENT/KEY`
in an existing project environment, and the worker passes its value to the
command as an environment variable (ADR-20261206154100,
[release compatibility](../release-compatibility.md#sandbox-job-secret-references)).
`faas_sandbox_job_secrets` in `group_vars/control_plane/sandbox_sessions.yml`
renders apid's `FAAS_SANDBOX_JOB_SECRETS`; it does not need steps. The switch
gates provisioning (`PUT /v1/sandbox-job-secrets/...`) and admission of jobs
with `secrets`. With it off, apid still runs admitted jobs, enforces output
access and accepts revocation.

Before turning it on: every apid replica runs rc.415 or later and the
`sandbox_job_secrets` table exists (`SELECT to_regclass('sandbox_job_secrets')`).
Values are sealed to the same account recipients as env secrets, so nothing
else needs provisioning.

Verify: `systemctl show faas-apid -p Environment` shows
`FAAS_SANDBOX_JOB_SECRETS=1`. With an account-wide key holding
`secrets:write`, `printf %s VALUE | gregale sandbox job secret set
demo/test/TOKEN --from-stdin` answers `Stored demo/test/TOKEN (version 1)`;
`gregale sandbox job run --secret TOKEN=demo/test/TOKEN -- sh -c 'test -n "$TOKEN"'`
succeeds; a session-scoped or `secrets:read`-less key is refused (403). The
`TestSandboxJobs` journey's `secret_reference` step checks all of this and
revokes its credential.

Commands can print the value: logs and reports of jobs with bindings need
`secrets:read`, reports are download-only, and the job's session refuses data
tokens and forks.

Off: set `faas_sandbox_job_secrets: false` and converge; new provisioning and
admission stop. Before rolling apid back to a release without these checks,
also drain the jobs that carry bindings
(`SELECT count(*) FROM sandbox_jobs WHERE request ? 'secret_bindings' AND state NOT IN ('succeeded', 'failed', 'cancelled')`
reaches 0) and delete their reports or let them expire.

## 12. Template-backed sandbox jobs

`gregale sandbox job run --template NAME` (API `template`) boots the job in
a sandbox template's newest ready build, pinned at admission, instead of the
default image (ADR-20261206154100,
[release compatibility](../release-compatibility.md#template-backed-sandbox-jobs)).
`faas_sandbox_job_templates` in `group_vars/control_plane/sandbox_sessions.yml`
renders apid's `FAAS_SANDBOX_JOB_TEMPLATES`. With it off a template job is
refused with `sandbox_unsupported` (`template:`).

Before turning it on: every sandbox agentd and schedd replica runs rc.415 or
later (the pinned build shipped with #8561), and template sessions work:
`gregale sandbox template publish DIR` reaches `ready`, and
`gregale sandbox session create --template NAME` boots it.

Verify: `systemctl show faas-apid -p Environment` shows
`FAAS_SANDBOX_JOB_TEMPLATES=1`; `gregale sandbox job run --template NAME
--source DIR -- CMD` succeeds and `gregale sandbox job get ID --json` shows
`template` and `template_build_id`. The `TestSandboxJobs` journey's
`template` step does this with a template it publishes and deletes.

Off: set `faas_sandbox_job_templates: false` and converge; new template
jobs are refused. Before rolling agentd or schedd back, also let the
template jobs already admitted finish
(`SELECT count(*) FROM sandbox_jobs WHERE request->>'template' <> '' AND state NOT IN ('succeeded', 'failed', 'cancelled')`
reaches 0).

## 13. Sandbox identities

`sandbox_identity_enabled` lets paid accounts create sessions that mint OIDC
tokens (ADR-20261223213000). Before turning it on:

1. Check that every apid and every vmmd runs a release with this ADR. An older
   apid does not check the `sandboxes:identity` scope.
2. Check that each sandbox node has the workload identity key
   ([workload identity](../workload-identity.md#provision-with-ansible-adr-1141))
   and that the issuer URL serves the matching JWKS.
3. Set the switch, create a session with `--identity test`, and run
   `gregale identity-token --audience test` in it.

Turning the switch off stops new tokens at once. Tokens already minted last up
to five minutes.

## 14. Sandbox jobs started by GitHub

`faas_sandbox_job_pull_requests` in `group_vars/control_plane/sandbox_sessions.yml`
renders `FAAS_SANDBOX_JOB_PULL_REQUESTS` for apid and githubd
(ADR-20261223224611). It turns on triggers, Checks, Re-run, pushes, schedules,
matrix runs and pipelines. Pull request runs also need
`faas_githubd_automation_events` (`FAAS_GITHUBD_AUTOMATION_EVENTS` on githubd),
which feeds agent automations and Postgres rehearsals too.

Before turning it on: apid runs rc.423 or later, and is restarted before githubd.

Verify: `scripts/e2e-journeys.sh --tier full --run '^TestSandboxJobPullRequests$'
--github-repo poyrazK/gregale-e2e-fixture` passes. The account's GitHub App must
see that repository. Re-run needs GitHub's own button: its API refuses a user's
token.

**Secrets on named branches** (amendment 12) have their own switch,
`faas_sandbox_job_trigger_secrets` (`FAAS_SANDBOX_JOB_TRIGGER_SECRETS` on apid). It
needs `faas_sandbox_job_secrets`. Turn it on once every apid runs a release that
has it. With it off, no trigger can allow secrets, no definition with a workflow
binding can be saved with them, and a run that needs them ends its Check as "The
definition uses secrets". The `secrets` step of `TestSandboxJobTriggers` checks a push and
a pipeline with it on.

Off: set `faas_sandbox_job_pull_requests: false` and converge. Started runs still
finish, and open Checks still get their result.

## 15. Sandbox connectors

ADR-20261226073706. Before turning them on, every node's vmmd, schedd, agentd
and gatewayd-internal run a release that carries them, and the agent base image
of that release is staged: an older guest refuses the names and the session
fails with `sandbox_private_unavailable`.

Set `faas_sandbox_connectors: true` in
`group_vars/control_plane/sandbox_sessions.yml` and converge the control plane.
apid and faas-bridged get `FAAS_SANDBOX_CONNECTORS=1`, and faas-bridged starts
if the laptop bridge had it off.

Verify: `systemctl is-active faas-bridged`, then the `connector` step of
`TestSandboxes`. faas-bridged logs `sandbox connector: connected` and
`disconnected` with the connector's id. `connector list` answers `unknown` when
apid cannot reach faas-bridged.

A restart of faas-bridged or apid drops every open connection; connectors
reconnect within seconds. To turn it off, set the variable to false and
converge: new sessions cannot name connectors, and running ones lose them.

## 16. Private networking

ADR-20261223130000, ADR-20261225075804. Before turning it on:

- Every node's vmmd, schedd, agentd and gatewayd-internal run a release that
  carries it, and the agent base image of that release is staged: an older
  guest refuses to start private access and the session fails with
  `sandbox_private_unavailable`.
- apid runs a release with the account flag `sandbox_private_networking`: an
  older apid opens private networking to every account as soon as a switch is
  on.
- For `faas_sandbox_private_callers` only: every compute node has private TCP
  service addresses on, `gatewayd_service_tcp_dns: true` included
  ([private-service-tcp](../ops/private-service-tcp.md)). Without it a create
  with `private.callers` succeeds, but the app cannot resolve
  `<session id>.sandbox.internal`. App instances that started before then must
  restart to resolve it.

The flag is off for every account by default. Release it to the owner account
first:

```sh
gregalectl flags allow --key sandbox_private_networking \
  --account-id <owner-account-id> --reason "private networking trial" --yes
```

Then set `faas_sandbox_private_apps`, `faas_sandbox_private_groups`,
`faas_sandbox_private_callers`, `faas_sandbox_private_org_apps` and
`faas_sandbox_private_tenants` to true in
`group_vars/control_plane/sandbox_sessions.yml` and converge the control plane.
Leave `faas_sandbox_private_callers` false until private TCP is on.

Verify: create a session with `private.group` from an account without the
flag; it answers 422 `sandbox_private_disabled`, "not on for this account".
Then run the private steps of `TestSandboxes` on the owner account, and widen
the rule after they pass.

gatewayd-internal records private calls as soon as there are any
(ADR-20270101075000). Customers can read them while the traffic log is on
(`FAAS_SANDBOX_TRAFFIC_LOG`): `gregale sandbox session calls list <id>` for a
session and `gregale app <slug> network sandbox-calls` for an app. A warning
`sandbox private calls: a report was lost` in its journal means a write
failed: up to 15 seconds of history are missing, the calls were served.

Taking the flag or a switch away refuses new sessions only. Sessions that
already have private access keep it until they end.

## Off switch

Set `faas_agentd_sandboxes: false` and converge the role. Existing sessions
end at their idle timeout. Unset `FAAS_SCHEDD_SANDBOXES` in schedd's drop-in
to refuse new placements.

## Still off

- **Persisted workspaces** (`faas_agentd_sandbox_workspaces`): need artifact
  store sizing and a billing decision.
- **Public TCP ports:** need tcpd on the edge (`faas_sandbox_tcpd_enabled`).
- **Checkpoints and named volumes:** see
  [SandboxCheckpointsVolumesSwitchOn](SandboxCheckpointsVolumesSwitchOn.md).
- **Sandbox tools** (sessions published as tools; need checkpoints): see
  [SandboxToolsSwitchOn](SandboxToolsSwitchOn.md).
- **Code interpreter and Ubuntu presets** (`faas_sandbox_code_interpreter`,
  `faas_sandbox_ubuntu` in `group_vars/control_plane/sandbox_presets.yml`):
  each renders its digest-pinned image into apid's `zz-faas-environment.conf`
  (`FAAS_SANDBOX_CODE_INTERPRETER_IMAGE`, `FAAS_SANDBOX_UBUNTU_IMAGE`). Turn
  one on, converge the control plane, then create a session with
  `{"preset":"code-interpreter"}` (run `print(1+1)` with `run_code`) or
  `{"preset":"ubuntu"}` (`ldd --version` answers glibc). The first start on a
  node pulls the image. The code interpreter also needs the account flag
  `sandbox_code_interpreter` (off for every account by default); release it to
  the owner account first with `gregalectl flags allow --key
  sandbox_code_interpreter --account-id <owner-account-id> --reason
  "code interpreter trial" --yes`, run the `TestSandboxes` journey there
  (`code_interpreter` logs the time to a ready session and to the first
  result), and widen the rule after it passes. Ubuntu needs the account flag
  `sandbox_ubuntu` in the same way; hosted repair does not. To move a pin, take the linux/amd64 child digest of
  the image's `:latest` from GHCR.
  Hosted repair (GitHub repair proposals and promotion repair patches on
  paid accounts, in Ubuntu repair sandboxes) has its own switch,
  `faas_sandbox_repair` (apid `FAAS_SANDBOX_REPAIR`), which needs
  `faas_sandbox_ubuntu` on.

## Sandbox CLI

New sessions install `gregale` during boot. Run `gregale whoami` inside the
session to see the authenticated sandbox ID. Template start and readiness
commands can also use the CLI after the scheduler records their VM placement. The CLI uses the
Firecracker host channel and works with networking disabled. If the image
already ships its own `gregale`, run `/run/faas/cli-bin/gregale` to use the
sandbox-authenticated command.

To grant a session access to a personal app, create it with
`gregale sandbox session create --cli-app my-app`. The API takes the same slug
in `cli_app`. The caller needs permission to create sandboxes and read apps.
Every process allowed to run in the linked session can use these commands.
Control-plane credentials need personal app-read access to enter a linked
session or share its data-plane access. A grant made with an API key stops
serving app reads when that key expires or is revoked.

Sessions that use a linked app or a protected workspace snapshot boot the
template build and commands selected at creation. Forks and restored
workspaces carry the app-read requirement. Purging a linked app ends its grant
and leaves that access requirement on the session and its copies.

The global hot runtime setting `sandbox_cli_app_grants_enabled` defaults to
`false`. Leave it off during the rollout. Enable it only after every apid
replica and the agentd, schedd, vmmd, imaged, and secretd instances serving
sandboxes run the updated release. Drain sessions issued by earlier builds of this
feature before enabling app grants. The CLI's sandbox identity works with
this setting off.

Before rolling back to a release without these access checks, turn the setting
off and confirm it is applied. Keep the updated control plane serving sandbox
requests until all protected sessions have ended and all protected workspace
snapshots and named profiles have been removed or expired and swept. All counts
below must be zero
before serving sandbox traffic from the older release.

```sql
SELECT count(*) FROM sandbox_sessions
WHERE requires_app_read AND state NOT IN ('closed', 'failed', 'expired');

SELECT count(*) FROM sandbox_workspace_snapshots WHERE requires_app_read;

SELECT count(*) FROM sandbox_browser_profiles WHERE requires_app_read;
```

- `gregale status` shows the app and its live deployment in the default
  environment.
- `gregale deployments --limit 10` shows recent deployments.
- `gregale logs --limit 50` shows the newest deployment's saved logs and
  identifies the deployment and its environment.

An app-linked session or a session created from a protected workspace uses
an immutable registry build. Create it with the default pull policy and
retry after the pull finishes if you get `Sandbox boot image unavailable`.
To force a refresh, pull the image separately before creating the protected
session. The session keeps its pinned revision across pauses and resumes.
A protected template session keeps its selected build even if the template
is deleted. Named profiles saved from protected sessions require personal
app-read access on restore. If a profile becomes protected after a session
was admitted, that session can resume using its own capture or workspace
without loading or saving the updated profile.

Use `gregale --json <command>` for machine-readable output. The grant uses
the app's ID, so it survives a rename. Reads require a live session and an
app that still belongs to an active personal account. Forked sessions get
their own identity and start without an app grant. The guest receives no
account API key.

## Browser runs

Hosted runs on browser sessions (ADR-20261223230500) use the desktop runs'
route, table and outboundd worker (section 7). Before turning them on:

- Every agentd, outboundd and vmmd runs a release that carries them. An older
  outboundd would give a browser run a desktop's tools.
- The agent base image with `act help_status` is staged on the agent-run
  nodes. On an older image `request_help` answers the model an error and the
  run goes on without a person.
- `faas_sandbox_browser_help` and the live view are on.
- `faas_sandbox_browser_type_secret` lets runs sign in with the session's
  typed credentials. It is separate: runs work without it, and ask a person.
  It needs `faas_sandbox_credentials` (section 8); without that a run started
  with credentials is refused (422).
- The `browser_runs` platform flag owns `POST /v1/browser-runs`. It is internal,
  so no account has it until a rule names one; its rules must include Hobby
  before Hobby accounts can start a run.
- The `desktop_runs` flag owns `POST` and `GET /v1/sandboxes/{id}/runs`, so an
  account needs it to start a run on a browser session it opened itself.

Then, in two converges (`group_vars/control_plane/sandbox_sessions.yml`):

1. `faas_sandbox_browser_run_workers: true`; agentd gets
   `FAAS_AGENTD_SANDBOX_BROWSER_RUNS=1`, and outboundd's worker
   (`FAAS_OUTBOUNDD_SANDBOX_DESKTOP_RUNS=1`) is on with
   `faas_sandbox_desktop_run_workers`, also when desktops are off.
2. `faas_sandbox_browser_runs: true`; apid gets `FAAS_SANDBOX_BROWSER_RUNS=1`.

Verify: a run on a browser session whose goal reads a page ends `succeeded`;
one that must sign in reaches `waiting_for_person`, and goes on after a person
takes control in the live view and hands it back. A `POST /v1/browser-runs`
run ends `succeeded` and its session closes with outcome `run_ended`. A `click` on
`/v1/sandboxes/{id}/actions` meanwhile answers `sandbox_desktop_run_active`.

#### Recipes

`faas_sandbox_browser_recipes: true` (ADR-20261226090000) serves
`/v1/browser-recipes` and runs that name a recipe. It needs browser runs on,
and every outboundd on a release that plays recipes: an older one ignores the
steps and gives the whole goal to the model. Verify: save a succeeded run,
start it again with `recipe` and `skip_answer: true`; the run ends `succeeded`
with `usage.calls` 0 and `recipe.state` `completed`. Off: `false` and
converge. Runs already started go on.

Off: `faas_sandbox_browser_runs: false`, converge, let active runs end, then
`faas_sandbox_browser_run_workers: false`.

#### Batches and schedules

`faas_sandbox_browser_batches: true` (ADR-20261226110000) serves
`/v1/browser-run-batches` and `/v1/browser-run-schedules`, and has apid start
their runs. It renders on only with `faas_sandbox_browser_runs`. To check, post
a batch of two inputs and read it until its `state` is `finished`; then save a
schedule a few minutes ahead and read
`/v1/browser-run-batches?schedule=<name>`. Turning it off starts nothing more;
runs that started go on.

## Signed browser requests

`signed_requests` (ADR-20261226130000) has a browser session sign its requests
as Gregale. Before turning it on:

1. Every compute node's schedd, vmmd and staged agent base image come from a
   release that carries it.
2. Make the key once, on the Ansible controller, in a directory of its own:
   `umask 077; openssl genpkey -algorithm ed25519 -out browser-signing.key`.
   Set `faas_browser_signing_source_dir` to that directory for
   `vmmd_service` and `control_plane_service`, and converge both.
3. `curl -si https://api.gregale.dev/.well-known/http-message-signatures-directory`
   answers 200 with one key and `Signature` headers.
4. Register the directory with Cloudflare (owner; Verified Bots, request
   signature).
5. `faas_sandbox_browser_signing: true` in
   `group_vars/control_plane/sandbox_sessions.yml`, and converge apid.

Verify: a session created with `signed_requests: true` that opens
`https://crawltest.com/cdn-cgi/web-bot-auth` gets 200 once the directory is
registered; without a valid signature the page answers 401 or 400. vmmd logs
`browser request signer unavailable` when it cannot read the key.

Off: `faas_sandbox_browser_signing: false`. New sessions are refused
`signed_requests`; open ones keep signing until they close. To stop those too,
remove the key from the compute nodes and converge `vmmd_service`.

## 15. Commands that keep a sandbox running

`faas_sandbox_keep_awake` in `group_vars/control_plane/sandbox_sessions.yml`
renders `FAAS_SANDBOX_KEEP_AWAKE` for apid (ADR-20261227143703 amendment 1). It
lets a background command keep its session running with nobody connected, until
its spend limit or the plan's run limit. apid puts both in the session's token,
so the switch needs no change on gatewayd-internal.

Before turning it on: vmmd and gatewayd-internal on every agent-pool node, and
the agent base image, run a release that carries it. A session started from an
older image refuses `keep_awake`.

Verify, on a session nobody else uses:

1. `gregale sandbox session exec ID --background --keep-awake --spend-limit 0.05
   -- sh -c 'while sleep 5; do date >> /workspace/beat; done'` and disconnect.
2. After 15 minutes the session is still `ready` and `/workspace/beat` has no
   gap longer than 10 seconds.
3. Kill the command. The session pauses after its usual idle time.

Off: set `faas_sandbox_keep_awake: false` and converge. New commands are refused
once the tokens already handed out expire. Running ones go on to their limits;
pause or delete the session to stop one.

## 16. MCP servers in sandboxes

`faas_sandbox_mcp` in `group_vars/control_plane/sandbox_sessions.yml` renders
`FAAS_SANDBOX_MCP` for apid and outboundd (ADR-20261231093237). A session created with `mcp`
calls the listed tools of the account's own MCP servers at
`http://127.0.0.1:2774/mcp`; the credentials stay in outboundd.

Before turning it on: outboundd and every compute node's vmmd run a release
that carries it, and the outbound relay is configured on those nodes. Then set
`vmmd_sandbox_mcp: true` for the compute nodes and converge them: it opens the
relay's host port to sessions started after vmmd restarts. Without it, or with
an older vmmd, a session's connections are closed. The guest image needs no
change.

Verify, on an account with an outbound integration for a test MCP server:

1. Create a session with `"mcp": {"servers": [{"name": "test", "integration":
   ID, "path": "/mcp", "tools": ["one-tool"]}]}`. The answer shows `mcp.url`.
2. In it, POST `tools/list` to that address: it lists `test__one-tool` alone.
3. A session created without `mcp` gets 403 there, and any other path of the
   address answers 404 in both.
4. `outbound_capability_calls_total{source="connection"}` counts the calls.

Off: set `faas_sandbox_mcp: false` and converge, then `vmmd_sandbox_mcp: false`. New sessions cannot name
servers, and running ones get 404 at once. To cut off one session, revoke the
API key that created it or delete it.

## 17. Live moves

ADR-20270101161500. With this on, a draining node's sessions are copied to
another node while they run and continue there after a short pause, with the
calls into them. Off, persistent sessions go through the shared store and
ephemeral ones end with `node_evacuated`.

Before the first switch, run the two-node move on real hosts with `make
test-metal` and `make leakcheck`; the unit tests do not cover Firecracker.

Turn on in this order, converging each before the next:

1. The release with its migrations on the control plane (agentd, schedd) and
   on every compute node.
2. `vmmd_sandbox_live_move: true` in
   `group_vars/compute_nodes/vmmd_sandbox_density.yml`. It starts no move, but
   turns on `FAAS_SANDBOX_DIFF_SNAPSHOTS`, which changes how pauses are taken.
   Sessions that were running before keep full snapshots: each round stops them
   for their whole memory. Wait for them to end or pause before step 4.
3. `faas_sandbox_resumable_calls: true` for the compute nodes. New calls into
   sessions then continue after a move. Sessions whose guest-init is older keep
   plain calls.
4. `faas_schedd_sandbox_live_move: true` in
   `group_vars/control_plane/agent_runs.yml`.

Check with a test session on a node you drain: keep a `gregale sandbox session
port-forward` open, drain the node, and confirm that the connection carries on
and that `schedd_sandbox_moves_total{outcome="moved"}` rises.
`schedd_sandbox_move_hand_over_seconds` is the pause's own copy. `no_target`
means no other node had room or a compatible CPU.

A drain reaches `maintenance` without waiting for sessions. Before you power a
node off, this must return nothing:

```sql
SELECT id, kind, state FROM sandbox_sessions
WHERE node_id = '<node id>' AND state NOT IN ('closed', 'failed', 'expired', 'paused');
```

To turn it off, set the switches to false in the opposite order. A move already
under way ends as an ordinary evacuation.

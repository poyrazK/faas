# ADR-20261208174206 · Sandbox credential brokering: secrets the guest never sees

- **Status:** proposed (owner decisions, 2026-12-08: usage "Placeholder swap", source "Secret groups + inline", allowlist "Yes, deny other ports", first release "Sessions, jobs, browser + desktop, gregale_sandbox")
- **Date:** 2026-12-08
- **Amends (when accepted):**
  - ADR-20261117185346 §4: `agentproxyd` terminates TLS for a session's brokered hosts, and only for them.
  - ADR-20261117091026 §2: a session's brokered hosts join its `allow` list.
  - ADR-20261027090013 §6: `registries` and `web` sessions may carry brokered credentials.
- **Builds on:** ADR-20261202083459 §1 (customer egress proxies sealed to the fleet and handed to `agentproxyd` in the VM's registration), ADR-20261130214124 (secret groups), ADR-20261110210000 (secretd opens the runtime seal domain), ADR-20261206154100 (sandbox jobs and their secrets).

## Context

An agent in a sandbox needs API keys: a GitHub token to push, an OpenAI key to call a model, a Stripe test key. Today the customer puts them in the session's environment. Everything in the guest can read them, including code the agent downloaded and a prompt-injected agent. A key read once is a key gone: it can be sent anywhere the session reaches, logged, or written into a commit.

Every sandbox VM with a network already leaves through the agent egress gateway. `agentproxyd` sees each HTTP and TLS connection on 80 and 443, names it from the SNI or Host header, and splices it without decrypting (ADR-20261117185346 §4). The same proxy already holds a secret the guest must not see: a customer egress proxy's URL, sealed by apid and opened by vmmd (ADR-20261202083459 §1).

The per-session domain allowlist the owner also asked for exists: `network.allow` and `network.deny` with an account default (ADR-20261117091026), and web mode reaches only TCP 80 and 443 behind DNS-gated egress. This ADR uses it and does not add another.

## Decision

### 1. A brokered credential

`POST /v1/sandboxes` takes `credentials`, a list of at most `SandboxCredentialsMax` (20):

```json
{
  "credentials": [
    {"env": "GITHUB_TOKEN", "hosts": ["github.com", "api.github.com"], "secret": {"group": "ci", "key": "GITHUB_TOKEN"}},
    {"env": "OPENAI_API_KEY", "hosts": ["api.openai.com"], "value": "sk-..."},
    {"env": "SERVICE_KEY", "hosts": ["*.example.com"], "value": "...", "headers": ["X-Api-Key"], "query": ["key"]}
  ]
}
```

- `env` is the variable the guest sees (an env name, unique in the list, not a platform name).
- `hosts` are where the value may go: 1 to `SandboxCredentialHostsMax` (10) lowercase DNS names of at least two labels. A name matches itself only. `*.example.com` matches every name below `example.com`, not `example.com` itself.
- The value comes from **exactly one** of:
  - `secret: {group, key}`, a value in one of the account's secret groups (§4);
  - `value`, given inline, `SandboxCredentialValueMinBytes` (8) to `SandboxCredentialValueMaxBytes` (4,096) bytes of printable ASCII (0x20–0x7E), for an inline value and a secret group value alike (secretd refuses another before the session is admitted). That also bounds a value's JSON at twice its length, which the registration body cap counts on.
- Where the value may be put (§3): always the `Authorization` header; also the header names in `headers` and the query parameters in `query` (at most 8 each).
- The session's `network.mode` must be `web` or `registries`. A `none` session has nowhere to send a credential, so it is refused. In `registries` mode every credential host must be a registry or git host (`api.SandboxRegistryHost`), since that mode resolves nothing else; a credential for another host is refused with a pointer to `web`.

The response and `GET /v1/sandboxes/{id}` show each credential's `env`, `hosts`, source (`group/key` or `inline`) and `placeholder`, never the value.

### 2. The placeholder

- apid draws one placeholder per credential: `gregale_ph_` and 32 characters of lowercase base32 (160 random bits). It is not a secret. It is stored in the clear on the session row.
- When the session boots, vmmd puts each placeholder in the guest's environment under its `env` name, beneath the session's own environment (a `session_env` call or a command's own variables can override it).
- Code in the guest uses the placeholder exactly as it would use the key. An SDK or CLI that wants `GITHUB_TOKEN` set gets a value, and every request it sends goes out through the proxy (§3).
- A placeholder that leaks is worth nothing: the proxy swaps it only on a request to one of its credential's hosts, inside TLS the proxy terminates.

### 3. The proxy swaps on the way out

**TLS only for brokered hosts.** On a 443 connection whose SNI matches a host of one of the session's credentials, `agentproxyd` terminates TLS with a leaf certificate for that name, signed by the session's CA (§5). Every other connection is spliced as today, undecrypted. Port 80 is never swapped: a credential is never sent in plaintext, and the request goes out with its placeholder.

**Each request:**

1. Its `Host` (HTTP/1.1) or `:authority` (HTTP/2) must equal the SNI name. Otherwise it is answered `421 Misdirected Request`, so domain fronting cannot carry a swap to another host.
2. For each credential whose `hosts` match, every occurrence of its placeholder is replaced with the value in:
   - `Authorization`, including inside the base64 of a `Basic` value (git over HTTPS sends `x-access-token:<token>` that way);
   - the credential's named `headers`;
   - the credential's named `query` parameters.
3. A placeholder anywhere else (another header, the path, the body) is left as it is. A placeholder of a credential whose `hosts` do not match is left as it is.
4. The request goes to the original destination address the guest dialled (already DNS-granted), with TLS verified against the gateway's system roots for the SNI name. It goes through the customer egress proxy when the session has one. HTTP/1.1, HTTP/2, WebSocket upgrades and trailers are carried.
5. In the response's headers, every occurrence of a value the request carried is replaced with its placeholder. Response bodies are not rewritten (see Consequences).

The politeness caps, the blocklist and the connection log apply as they do to a spliced connection. A brokered connection's log line says `brokered: true` and the number of swaps, never a value or a placeholder.

### 4. Where values come from

- **Inline** (`value`): apid seals it to the fleet recipient, bound to the session (§6), and keeps only the sealed bytes.
- **Secret group** (`secret`): apid never opens group values (ADR-20261130214124 §2: write-only). It calls a new secretd RPC, `SealSandboxCredential`, from a dedicated apid leaf, as `OpenAppSecretsForDeveloper` does:
  - secretd checks the group belongs to the session's account (personal, or the organization the session's account acts for), reads the current value itself, opens it with the runtime domain, and returns it sealed to the fleet recipient bound to the session. The plaintext never leaves secretd.
  - Every such open is recorded by secretd with the session id, the group, the key and the API key or person that created the session.
  - The value is fixed when the session is created. A later rotation of the group applies to new sessions only, as an egress policy does (ADR-20261117091026 §2).
- Using a group in a session needs what linking it needs (ADR-20261130214124 §3): the key's `secrets:write` scope, and for an organization's group the `org.manage_secret_groups` action. `deploy:write` alone does not grant it.
- As built in slice 4:
  - Only the session account's own groups can be used. A request with an organization's or an app's key is refused, until sessions check `org.manage_secret_groups`.
  - The apid leaf is `apid-sandbox-credentials.faas`, delivered by the `54-faas-sandbox-credentials.conf` drop-in when `faas_sandbox_group_credentials_enabled` is set.
  - secretd seals to the fleet recipient (`fleet.age.pub`, `FAAS_SECRETD_SANDBOX_CREDENTIAL_RECIPIENT`), the same one apid seals inline values to.
  - Seals are recorded in `sandbox_credential_seal_audit`.
  - `gregale_sandbox` sessions may use the account's groups; the explicit allow rule (§8) still bounds where a value can go.

### 5. The session CA

- At admission apid makes one ECDSA P-256 CA per credential set: one session's, or one batch's, whose sessions share the set:
  - subject `Gregale sandbox egress <credential set>`: apid draws the CA before the session row exists, and a fork keeps its source's set (`sandbox_sessions.credentials_set`);
  - **name-constrained** to the session's credential hosts (`permittedDNSDomains`; a `*.` host permits its parent's subtree);
  - valid from one hour before creation for `SandboxCredentialCAValidity` (400 days, the longest a persistent session's lifetime cap allows).
- The private key is sealed with the values (§6). The certificate is stored in the clear.
- Because of the name constraint, the key, if it ever leaked, could only vouch for the hosts the customer already brokered.
- Leaf certificates are made by `agentproxyd` on demand, one per (session, host), valid 24 hours and cached for the registration's life.

**Trust in the guest.** A host-only guest operation, `egress_trust` (vmmd only, like `grow_workspace`), carries the CA certificate and the placeholders. guest-init:

1. writes `/etc/gregale/egress-ca.pem` and the CA's SPKI hash to `/etc/gregale/egress-ca.spki`;
2. appends the certificate, once, to each system bundle that exists: `/etc/ssl/certs/ca-certificates.crt`, `/etc/pki/tls/certs/ca-bundle.crt`, and `/etc/ssl/cert.pem` when it is not a link to one of those;
3. adds to the platform environment, under the session's own: the placeholders, `NODE_EXTRA_CA_CERTS=/etc/gregale/egress-ca.pem`, and `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE` and `DENO_CERT` set to the first bundle it changed.

So OpenSSL, Go, curl, git, Python `requests`, Node, Bun and Deno trust it.

**Browsers.** `gregale-browser` and the desktop's Chromium flags read `/etc/gregale/egress-ca.spki` when it exists and add `--ignore-certificate-errors-spki-list=<hash>`, which Chromium honours for a chain containing that key. Java keystores and clients that pin certificates are not covered, and their requests to a brokered host fail TLS (Consequences).

**Order.** vmmd sends `egress_trust` once the guest answers and before the browser, the desktop or a restored template's commands start. A cold boot's manifest commands run before it: a template whose start command needs a credential gets it only from a warm restore. The docs say so.

A guest-init from before this ADR refuses the unknown operation. vmmd then destroys the VM and the session ends `failed` with `credential_broker_unsupported`. It fails closed, never with the key in the guest.

### 6. Sealing and transport

- apid seals one blob per session to the fleet recipient (`secretbox`, as for egress proxies). It is bound to the namespace `sandbox-credentials/<credential set id>`, a UUID apid draws for the session at admission, and holds the CA key and, for each credential, its placeholder, value, hosts, headers and query names.
- A **fork** copies the blob, the display fields and the credential set id. A fork's guest already trusts the CA and holds the placeholders, because it restores the source's memory. A chain of forks can outlive the CA: past its NotAfter the proxy issues no leaf and vmmd refuses to wake the session (`credential_broker_unsupported`), so it never runs with broken trust unannounced.
- A **batch create** admits its sessions with one credential set: they share the CA, the placeholders and the seal record, as forks do.
- A **cold boot with template commands** (an image or template session): guest-init runs the manifest's start command before vmmd's `egress_trust`, so vmmd also stages `sandbox-egress-trust.json` (the CA and the placeholders, no value) beside `sandbox.json`. guest-init installs it before Docker and the commands start; the later `egress_trust` finds it installed. The start, ready and code-interpreter commands get the placeholders like any command.
- Like the egress proxy fields, the blob, the origin id and the CA certificate travel:
  - on the session row (`sandbox_sessions.credentials_sealed`, `credentials_set`, and `credentials` jsonb for the display fields; the CA certificate is inside the blob);
  - then on the claim, agentd's start frame, schedd's `SandboxRunStart`, vmmd's `RunSandboxStart`;
  - then in vmmd's agentproxy registration.
- vmmd opens the blob with the fleet identity and checks the namespace. It sends the CA key and the credentials in the registration (`PUT /v1/registrations/{addr}`), inside the agent tunnel. The body limit grows to `AgentEgressRegistrationMaxBytes` (256 KiB): values are printable ASCII and vmmd encodes them without HTML escaping, so they take at most twice their length. A gateway that cannot take the broker ends the session as `credential_broker_unsupported`.
- `agentproxyd` keeps all of it in memory only, for the registration's life. The guest never receives a value or the CA key.
- **Fails closed** (as ADR-20261117091026 §3):
  - A vmmd that brokers says so in `booted.credential_broker`. agentd ends a session with credentials that boots without it, `failed` with `credential_broker_unsupported`.
  - vmmd refuses a session with credentials on a node without the agent egress gateway's proxy (`egress_proxy_unavailable`).
  - `agentproxyd` refuses a registration with credentials it cannot use (`400`), so vmmd refuses the boot.
- apid refuses `credentials` (`sandbox_unsupported`) while `FAAS_SANDBOX_CREDENTIALS` is off.

### 7. The allowlist

- When the session has an effective `allow` list (its own or the account's), each credential host must fall under an account `allow` rule if the account has any. A `*.` host falls under a rule when its parent does.
- The credential hosts are added to the session's `allow`. A session cannot widen the account's policy through credentials.
- A `deny` rule that matches a credential host refuses the session (`422`), since the credential could never be used.
- Web mode already reaches only TCP 80 and 443 behind DNS gating (ADR-20261112121456), and registries mode only its registries on 443. So "other ports denied" already holds, and nothing is added for it.

### 8. Surfaces

The first release (owner) carries credentials everywhere a session is made:

- **API:** `POST /v1/sandboxes`, and `POST /v1/sandboxes:batch_create` with the same body.
- **CLI:**
  - `gregale sandbox session create --credential ENV=group/key@host[,host]` and `--credential-value ENV@host[,host]`, which reads the value of the local environment variable ENV (as `docker run -e ENV` does), never argv;
  - `gregale sandbox session get` shows the credentials.
- **SDKs:** the TypeScript and Python E2B shims (`credentials`) and the Agents SDK.
- **MCP:** `gregale_create_sandbox` takes group-sourced credentials only. An MCP client must not pass a raw key through a model's context.
- **`gregale_sandbox`** (stateless agents) takes group-sourced credentials only, for the same reason. The model also picks the hosts there, and no person approves the call. So each host must fall under an explicit allow rule of the account's egress policy. An account with no allow rules refuses an agent's credentials. Otherwise a prompt-injected agent could send a group value to a host of its own choosing.
- **Browser and desktop sessions:** the same `credentials`, trusted by Chromium (§5).
- **Jobs** (ADR-20261206154100, PR #8561): a job's secret bindings gain `broker: {hosts, headers?, query?}`. A brokered binding becomes a credential of the job's session in place of an environment value:
  - apid opens the job secret when it admits the job, as it already does for the command's environment, and seals it with the session's credentials;
  - the command's environment leaves it out, since the guest already holds its placeholder;
  - the CLI form is `--secret ENV=PROJECT/ENVIRONMENT/KEY@HOST[,HOST]`.

### Limits (`pkg/api/limits.go`)

| Limit | Value |
|---|---:|
| `SandboxCredentialsMax` | 20 per session |
| `SandboxCredentialHostsMax` | 10 per credential |
| `SandboxCredentialValueMaxBytes` | 4,096 |
| `SandboxCredentialValueMinBytes` | 8 |
| `SandboxCredentialsSealedPlainMaxBytes` | 192 KiB |
| `SandboxEgressTrustCAMaxBytes` | 8 KiB |
| `SandboxCreateRequestMaxBytes` | 640 KiB |
| `AgentEgressRegistrationMaxBytes` | 256 KiB |
| `SandboxCredentialFieldsMax` | 8 headers and 8 query names per credential |
| `SandboxCredentialCAValidity` | 400 days |
| `SandboxCredentialLeafValidityHours` | 24 |
| `AgentEgressBrokerLeavesMax` (host certificates agentproxyd caches per brokered registration; one key signs them all) | 64 |

## Rollout

Each step is expand-only and dark behind apid `FAAS_SANDBOX_CREDENTIALS`.

1. **Slice 1:** `agentproxyd` brokering (§3, §5 leaves) and its registration fields, with unit tests on a fake upstream.
2. **Slice 2:** guest-init `egress_trust`; vmmd opens the blob, registers, sends `egress_trust`, reports `booted.credential_broker`; protos.
3. **Slice 3:**
   - the API with inline values;
   - the migration, the claim and the transport through agentd and schedd;
   - the allowlist merge;
   - the CLI, the SDKs and the docs.
4. **Slice 4:** the secretd `SealSandboxCredential` RPC and group-sourced credentials, plus MCP and `gregale_sandbox`.
5. **Slice 5:** browser and desktop Chromium trust, and jobs after #8561 merges.

`agentproxyd` and vmmd must run the release before the flag is turned on. A metal check comes before it is turned on. A session with a credential for a local HTTPS test host must:

- see only the placeholder in its environment;
- succeed on a request carrying the placeholder in `Authorization`;
- see the upstream receive the real value;
- have a request with the same placeholder to another host arrive unchanged;
- have a request with a mismatched Host answered 421.

## Consequences

- **What the guest can still do with a credential:** use it against its hosts, for as long as the session lives. Brokering stops theft, not misuse: an agent with a GitHub token can still delete a repository through the proxy. Scope the token.
- **Echoes:** response headers and trailers are scrubbed of every form of a value the request carried: the value, its query and path escapes, and the Basic token that held it (a redirect's `Location` repeats the query). The 8-byte minimum keeps scrubbing from rewriting unrelated headers. Bodies are not scrubbed. A brokered host that echoes a credential in a response body (a debugging endpoint) hands it to the guest. Broker only to hosts you trust with the value. The docs say so.
- **Pinned certificates:** clients that pin certificates, and the Java default trust store, fail TLS to a brokered host. Everything else is unchanged: only brokered hosts are terminated.
- **What the gateway can see:** brokered hosts' traffic is decrypted on the gateway, in memory, so the gateway sees those requests and responses. It already sees every connection's destination. Nothing of a brokered connection is stored beyond the connection log line.
- **Cost:** a brokered connection costs the gateway a TLS handshake each way and HTTP parsing. That is bounded by the existing per-VM connection caps.

## Rejected alternatives

- **Header injection without a placeholder.** Many CLIs refuse to start without their token variable, and an injected header would reach a host whatever the guest meant to send. Owner chose the placeholder swap.
- **Terminating every connection.** It breaks pinned clients everywhere and puts every session's traffic in the clear on the gateway, for no gain on hosts without a credential.
- **A per-account CA.** One key would vouch for every session's hosts. A per-session, name-constrained CA limits a leak to one session's hosts.
- **apid opening group values.** Group values are write-only and opened only by secretd. Resealing inside secretd keeps that true.
- **Swapping in bodies.** That means rewriting arbitrary encodings and lengths, and a body is where an attacker would put a placeholder to make a brokered host store the value somewhere readable.

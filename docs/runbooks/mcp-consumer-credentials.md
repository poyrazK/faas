# Per-customer credentials for sold MCP servers

Operational owner: the apid owner (gateway and vmmd paths with their owners).
ADR: [ADR-20261206150000](../adr/20261206150000-mcp-consumer-credentials.md).
Dark behind the `mcp_consumer_credentials` platform flag, which gates only
*declaring* fields: once an app declares one, the gateway enforces it whatever
the flag says.

## How a value moves

1. **Entry.** The customer sets a value on the hosted page
   (`/v1/consumer-signup/APP/credentials?token=…`, link valid 1 h), with
   `gregale mcp server credentials set` (consumer key), or through the API.
   apid seals it to the **consumer** seal domain's recipient. apid cannot
   open it.
2. **Call.** gatewayd-internal strips client-sent `Gregale-Consumer-*` and
   `Gregale-Credential-*`, sets `Gregale-Consumer-Id`, and for each field the
   customer has set puts a *reference* (no value) in the forward. A missing
   required field is refused before wake, unbilled: JSON-RPC `-32042` with the
   page link for MCP calls, `428 consumer_credential_required` otherwise.
3. **Open.** The instance's vmmd asks secretd
   (`OpenConsumerCredential`) as its node; secretd checks the node runs the
   app, the row belongs to the app, and the seal binding (account, app,
   consumer, field), records `secret_open_audit`, and returns the value.
   vmmd adds `Gregale-Credential-<name>`. Any failure refuses the call (503).
4. **Fetch mode.** For `--delivery fetch` fields vmmd adds
   `Gregale-Credential-Ticket` instead: 32 random bytes in vmmd memory, valid
   for that instance, consumer and fields while the request runs (≤ 15 min)
   and 60 s after. The guest exchanges it at
   `$FAAS_CONSUMER_CREDENTIALS_ENDPOINT<name>` (metadata address); vmmd opens
   the value only then. A vmmd restart ends every ticket.

## Keys

The consumer domain lives on the control plane only: secretd holds
`/etc/faas/secrets/domains/consumer.age` (0400, systemd credential), apid
holds `consumer.age.pub`. No compute node gets it.

Create and stage once per environment. With the key escrow
(`SEAL_DOMAIN_KEY_SOURCE=escrow`): Actions → Seal-domain key escrow, mode
`init`, domain `consumer`, then set `SEAL_DOMAIN_CONSUMER_AGE_RECIPIENT` to
the printed recipient (see [seal-domain-key-escrow](seal-domain-key-escrow.md),
step 4). An environment that still uses GitHub secrets generates the pair
locally and stores both `SEAL_DOMAIN_CONSUMER_AGE_KEY` and the recipient:

```
gregalectl seal-domain init --domain consumer --dir ~/gregale-seal/<environment>   # consumer.age + consumer.age.pub
```

Then roll out the control plane. CD's
`scripts/ci/seal_domain_vars.sh` stages both on control-plane hosts; the
`seal_domains` role installs them and apid's drop-in
(`FAAS_SEAL_DOMAIN_CONSUMER_RECIPIENT_PATH`), and `secretd_service` adds
`FAAS_SECRETD_CONSUMER_IDENTITY` on its next converge.

Unstaged, the role removes both files: apid answers entry with
`503 consumer_credentials_unavailable` and secretd refuses opens, so calls
needing a credential fail closed (503). Values already stored stay sealed.

**Rotation.** Escrow the old identity as `consumer.age.previous` and the new
one as `consumer.age`, and update `SEAL_DOMAIN_CONSUMER_AGE_RECIPIENT`. CD
stages both; secretd loads the previous one beside the new
(`faas_seal_domain_consumer_previous`) and opens values sealed to either, and
apid seals new values to the new recipient. Once every secretd reports
`faas_seal_domain_loaded{domain="consumer"} 1` after that converge, re-seal
the stored values on a control-plane node that holds both identities:

```
gregalectl seal-domain verify --domain consumer --publish
gregalectl seal-domain migrate --domain consumer --readers-verified
gregalectl seal-domain migrate --domain consumer --check   # fails while consumer.age.previous still opens a value
```

The pass compares each envelope before it writes, so a value a consumer
replaces meanwhile wins and is counted as changed; run it again until the
check passes, then remove `consumer.age.previous` from the escrow and
converge. A value counted as failed opens with neither identity: its
consumer must set it again.

## Symptoms

| Symptom | Likely cause | Check |
| --- | --- | --- |
| Entry answers `503 consumer_credentials_unavailable` | apid has no recipient | `systemctl cat faas-apid` shows the consumer drop-in; CD staged `SEAL_DOMAIN_CONSUMER_AGE_RECIPIENT` |
| Customers' calls answer 503 after the value is set | secretd cannot open (no identity, wrong key) or vmmd cannot reach secretd | vmmd log `consumer credential unavailable; refusing the request`; secretd log for `OpenConsumerCredential`; `FAAS_SECRETD_CONSUMER_IDENTITY` in `systemctl cat faas-secretd` |
| Calls answer 503 on one node only | that vmmd predates slice 3 (refuses references) or fetch mode (refuses ticket references) | node's vmmd version; the forward fails closed by design |
| `-32042` keeps coming after the customer set the value | the gateway's link fetch or store read failed, or the field name differs | gateway log `consumer credentials unavailable`; `gregale mcp server credentials list --app APP` |
| Removed value or new required field takes up to 60 s | the gateway missed apid's `consumer_credentials_changed` notify and waits out its cache | gateway log for LISTEN reconnects; a missed notify flushes the cache on resync |
| Guest fetch answers 403 `ticket_invalid` | ticket expired (request ended > 60 s ago), another instance, or vmmd restarted | fetch during the request |

Never paste a customer's value into a ticket or log. The APIs show only
names, "set" state and `updated_at`.

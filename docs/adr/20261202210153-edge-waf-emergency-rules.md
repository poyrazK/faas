# ADR-20261202210153: WAF emergency rules

- **Status:** proposed
- **Date:** 2026-12-02
- **Related:** ADR-831 (edge WAF; amendments 13, 21, 22, 25), ADR-1700
  (platform flags and runtime config receipts), ADR-132 (gateway runtime
  config watcher), ADR-20261020105000 (suggested protections)

## Context

The edge WAF scores requests with the OWASP Core Rule Set through Coraza
(`github.com/corazawaf/coraza-coreruleset/v4`, pinned since 2026-10-11).
Rules change only when that module is bumped and gatewayd is released.
When an exploit is published for a framework our customers run, nothing
stops it until CRS ships a rule and we release; Cloudflare's managed
ruleset ships a rule the same day. Most apps also have no `kind=waf` rule
(the WAF is Pro and Scale, opt-in), so they get no CRS rule even then.

Operators need a way to put a narrow rule in front of every app within
minutes, see what it catches before it refuses anything, and take it back
as quickly.

## Decision

1. **Emergency rules protect every app.** A set of platform-managed rules
   runs in-path on every request to every app on every plan, whether or
   not the app has a `kind=waf` rule. Each rule targets one exploit and
   must be high-confidence: the set is a virtual patch, not a second rule
   set. Apps with a `kind=waf` rule run it as well as their own rule.

2. **Written in SecLang, run by the Coraza engine we already ship.**
   Each rule is one `SecRule` (a chain counts as one) in the ModSecurity
   language CRS and published virtual patches use, so a vendor's patch
   can usually be adapted rather than rewritten. Gregale owns the rule's
   frame, not the operator:
   - **Id:** emergency rule `GM-NNNN` has SecLang id `10000 + NNNN`
     (the 1–99,999 range ModSecurity reserves for local rules; CRS uses
     900,000–999,999).
   - **Phases 1 and 2 only:** request line, headers, query and the body
     prefix the in-path check already reads (ADR-831 amendment 22).
     Response phases are refused.
   - **Disruptive actions are Gregale's:** the operator's `deny`, `drop`,
     `block`, `redirect`, `allow`, `ctl:`, `exec`, `setvar` on anomaly
     scores and `SecAction` are refused. The rule only matches; its mode
     decides what a match does. A match refuses directly; it is not added
     to an anomaly score.
   - **Size:** at most `EdgeWAFEmergencyRulesMax` rules (50) and
     `EdgeWAFEmergencyRuleBytes` (8 KiB) each, in `pkg/api/limits.go`.

3. **Operators push each rule as hot config, in observe or block.** The
   set is one runtime config key, `edge_waf_emergency_rules` (ADR-1700),
   holding each rule's id, title, reference (CVE or advisory), SecLang and
   mode: `observe` (record matches, refuse nothing), `block` (403) or
   `off` (the kill switch). `gregalectl waf-emergency list|check|add|mode|remove`
   edits it. The usual path is observe, read the fleet-wide matches, then
   block; for an exploit already in use the operator adds the rule in
   block. Every change is a new version with the operator and a reason
   recorded, like other runtime config.

4. **Validated before it reaches traffic, applied all or nothing.**
   `gregalectl` compiles the whole set with `pkg/edgewaf` before it writes.
   apid does not link Coraza, but it parses each rule's frame
   (`api.EdgeWAFEmergencyRuleFrame`) and refuses a value outside it, so a
   rule written another way (`gregalectl config set`) cannot store a
   disruptive action, a wrong id or a response phase; only a rule whose
   SecLang does not compile, such as a bad regular expression, gets past
   apid and is refused by the gateways. What customers see and may exclude
   is the newest version a gatewayd-internal runs, from the apply receipts,
   not the stored value; a customer may also exclude a stored rule the
   gateways do not run yet. Each gatewayd compiles the set again when
   it applies the new version, rules in `off` included, so switching a rule
   on cannot fail. A set that fails to compile is not applied: the gateway
   keeps the previous set, or, just after a restart, runs the newest earlier
   version that compiles, so a bad edit never leaves part of a set running
   or a node without rules. Its failed receipt names the version it runs
   instead (`[running vK] …`, v0 for none), since a gateway keeps one
   receipt per key. A gateway with in-path checks disabled reports every
   version failed, running none.
   Operators see receipts per daemon, as for platform flags.

5. **One small engine per gateway, in the request path.** gatewayd keeps
   one compiled emergency engine, shared by every app, and checks each
   request against it after the app's access and rate edge rules (JWT, IP,
   limit, body cap, throttle), which refuse a request before any WAF check,
   and before the app's own `kind=waf` rule. Emergency checks
   have check slots of their own (`EdgeWAFEmergencySlots`: half of
   the `kind=waf` slots of ADR-831 amendment 12, rounded up, at least two
   since amendment 1, in a
   separate pool, so `kind=waf` load can never switch emergency rules off;
   the two pools together exceed one slot per processor but one, so a flood
   of both can hold every processor) and a per-app time budget of their own
   (`EdgeWAFEmergencyMsPerAppPerSecond`), apart from the `kind=waf` ones
   (ADR-831 amendment 21), so a flood of emergency checks never takes a
   `kind=waf` check's slot or budget, nor the reverse; a check skipped
   over budget lets
   the request through and is counted by reason, as for `kind=waf` block.
   A check is charged its body-free estimate up front and its measured
   time when it ends, so request bodies cannot drain the budget faster
   than the rules spend. The latency gate is measured before rollout:
   with the full 50-rule set, the added p95 must stay under 0.3 ms at 500
   req/s on the reference test box (revised to a per-rate gate by amendment 1). With no rule in observe or block the
   check is skipped entirely, and so is it for an app that excludes every
   active rule. A body is read (the same in-path prefix `kind=waf` reads,
   once per request) only while an active rule the app has not excluded is
   in phase 2, and only where `edge_waf_inline_body` is released, as for
   `kind=waf`. `FAAS_EDGE_WAF_INLINE_DISABLED=1` turns emergency checks off
   with the other in-path checks. Signals:
   `gateway_waf_emergency_checks_total{outcome}`,
   `gateway_waf_emergency_skips_total{app,reason}`,
   `gateway_waf_emergency_matches_total{app,rule,action}` and
   `gateway_waf_emergency_check_seconds`.

6. **Customers see emergency matches and can exclude a rule.** A match is
   recorded as a WAF event (`detected` in observe, `blocked` in block)
   whose `rule_id` is the emergency rule's stable UUID (a UUIDv5 of its
   `GM-` id, so `edge_rule_events` needs no schema change) and whose WAF
   rule ids hold its SecLang id. Events, the WAF review and `gregale edge
   rule events` label it "Gregale emergency rule GM-NNNN". Emergency
   events are sampled per rule and app and take at most a quarter of a
   gateway's event queue, so a scan across many apps cannot crowd out the
   events of customers' own rules;
   `gregale edge rule emergency list` (`GET /v1/apps/{slug}/edge-rules/waf-emergency`)
   shows each active rule's title, reference and mode, never its SecLang.
   A customer can exclude a rule for one app
   (`gregale edge rule emergency disable GM-NNNN --app`, `enable` to undo;
   `PUT`/`DELETE .../waf-emergency/{rule}/exclusion`), at most 50 per app.
   Exclusions are customer intent, owned by apid in
   `app_waf_emergency_exclusions`; a change notifies `app_changed`, each
   gateway drops the app from its cache and reads the exclusions with the
   app. `app_changed` also clears the app's cached responses (`kind=cache`)
   on every gateway: excluding or including a rule is rare, so this is
   accepted rather than adding a narrower notification; a failed read fails the app's resolve, so the gateway serves the
   last-known-good app within the stale window and counts
   `gatewayd_waf_emergency_exclusion_read_failures_total`. The WAF review
   reads the app's own rules' detections before the emergency rules', under
   one bound, so a fleet-wide scan cannot push them out. A dashboard Exclude button can follow on the same API. The block
   response names the rule so a customer whose traffic is refused knows
   what to exclude.

### Rejected

- **Only apps with a WAF rule.** Lower risk, but it leaves most apps
  unprotected, which is the gap this ADR closes.
- **Gregale's own edge-rule conditions instead of SecLang.** Simpler to
  validate, but every public patch would need translating under time
  pressure.
- **Always observe first, or always block.** A fixed observe period slows
  the response to an exploit already in use; always blocking lets one bad
  rule refuse traffic on every app at once.
- **Shipping rules with gatewayd releases.** That is the delay this ADR
  removes.

## Consequences

- An operator can protect every app against a new exploit in minutes and
  take the rule back with one command, with per-node receipts.
- Every request pays a small in-path check whenever a rule is active. The
  50-rule cap and the latency gate in decision 5 bound it; an empty set
  costs nothing.
- A bad rule in block refuses traffic on every app at once. Observe first,
  the per-rule kill switch, customer exclusions and the named block page
  limit the damage; this is the trade for same-day coverage.
- Over-budget checks still let requests through, as for `kind=waf` block;
  an attacker who exhausts an app's budget is not checked. Closing that
  is separate work.
- Operators now own a rule set: each rule needs a reference and an owner,
  and is removed once CRS covers the exploit and the bump is released.

## Amendment 1 (2026-12-04): measured gate, faster rules, more slots

The latency gate in decision 5 (added p95 under 0.3 ms at 500 req/s with 50
rules) was set from a microbenchmark of about 60 µs per check. Measured in
the real gatewayd-internal on the 4-vCPU test box
(`TestEdgeWAFInlineLoad_E2E` with `FAAS_E2E_WAF_LOAD_EMERGENCY=50`: the
starter library, now `pkg/edgewaf/emergency_library.json`, plus generated rules
over the URI, headers, cookies and arguments), the check cost 0.4 ms at the
median, 0.7–2.0 ms at p95, and skipped 1–5% of checks at 500 req/s. A
check's cost grows with the rule count, about 3–4 µs per rule, and a third
of it was regular expressions run over values that cannot match.

1. **Emergency rules run `@rx` as `@grx`** (ADR-831 amendment 10), as CRS
   does: its pre-filter skips a regular expression for a value without the
   literals any match needs, and its per-app cache answers repeated values.
   Coraza's own pre-filter stays off (corazawaf/coraza#1790).
   `TestEmergencyGrxEquivalence` holds the verdicts equal to stock `@rx`.
   This halved the cost: median 0.19 ms, p95 0.4–0.5 ms up to 250 req/s.
2. **Emergency check slots are half the `kind=waf` slots, rounded up, at
   least two** (was a quarter, at least one). One slot on a 4-vCPU node
   queued checks at 500 req/s.
3. **The gate is per rate:** with the full 50-rule set, the check's p95 is
   at most 0.5 ms up to 250 req/s and at most 1 ms at 500 req/s, and at
   most 0.5% of checks are skipped. The load test enforces it
   (`FAAS_E2E_WAF_LOAD_GATE=1`). Real sets are a few rules (the starter
   library is five) and cost far less; 50 is the worst case the cap allows.

Rejected: skipping whole rules per request from one scan for every rule's
literals. It would make 50 rules cost about as much as one, but the scan
would have to see each value exactly as every rule's transforms and body
parsers do, or it could skip a rule that should match.



## Amendment 2 (2026-12-04): operator report before blocking

Deciding to block meant reading `gateway_waf_emergency_matches_total` by
hand and each app's WAF review in turn. `GET /v1/admin/obs/waf-emergency`
(`gregalectl waf-emergency stats`) reports, for a window of 5 minutes to 7
days (default 24 hours), each rule's matches by action and how many apps it
matched, from Prometheus, which counts every match; for the
`ObsWAFEmergencyAppsPerRule` apps it matched most, each app's slug,
whether it excludes the rule and a hint from its sampled events (at most
`ObsWAFEmergencyEventsPerApp`): `likely_attack` when half or more came
from clients that hit `EdgeWAFReviewScannerPaths` paths or more,
`possible_false_positive` when they meet the WAF review's evidence for a
likely false positive (ADR-831 amendment 25: enough clients on enough
networks, none above half, over at least two hours), else `review`. It also
gives the check's outcomes, its skips by reason and its p95. Rules in the
stored set come first; a rule since removed that still matched in the
window is listed as `retired`. The hint never blocks or excludes anything:
it tells the operator which examples to open first.

## Amendment 3 (2026-12-04): customers see each rule's matches

An app's owner could list the active rules but not whether any of them
matched the app's traffic; the matches were only sampled events in the
WAF review, mixed with the app's own rules.

1. `GET /v1/apps/{slug}/edge-rules/waf-emergency?window=1h|24h|7d`
   (default 24h) gives each active rule's `observed` and `blocked` counts on
   the app's requests, with `window` and `matches` (`observed`,
   `unavailable` or `not_configured`). apid reads them from the gateways'
   `gateway_waf_emergency_matches_total{app,rule,action}`, which counts every
   match, with a 3 s budget; a slow or missing metrics store costs the list
   its counts, never the list. An exclude or include answers without them.
2. The WAF review's `rule` filter also takes a GM id, read as the rule's
   event rule id, so `gregale edge rule waf review --rule GM-0001` shows one
   rule's example requests. `gregale edge rule emergency list` shows the
   counts (`--window`) and that command for each rule that matched.

Rejected: counting in `edge_rule_hit_counts` like the app's own rules. Its
key is `(rule_id, bucket_start, outcome)` with no app, and one emergency
rule spans every app, so it would need a new key and a migration for
counts the per-app counter already has.

## Amendment 4 (2026-12-04): per-network budget, refuse over-share floods

The consequence above (an attacker who exhausts an app's budget is not
checked) is narrowed:

1. Each client network on an app, its /24 or IPv6 /48 (an IPv4-mapped
   address is IPv4), has a share of the app's emergency budget: 50 ms a
   second, burst 100 ms, a fifth of the app's
   (`EdgeWAFEmergencyMsPerNetwork*` in `pkg/api/limits.go`). A check is
   charged to the network first, then the app; one the app's budget refuses
   costs the network nothing. A request without a known client address is
   charged to the app alone. A gateway tracks at most 100,000 networks and
   resets the map past that.
2. A network over its share while a block-mode rule the app has not
   excluded applies gets 429 `waf_emergency_network_limited` with
   `Retry-After: 1`, not a pass: flooding from one network no longer carries
   an exploit past a block rule. With only observe rules it passes
   unchecked, since observe never refuses traffic. Metrics:
   `gateway_waf_emergency_checks_total{outcome="refused"}` and
   `gateway_waf_emergency_skips_total{reason="network_budget"}`.

Consequences: a legitimate client sending thousands of requests a second
from one /24 to one app gets 429s while a block rule is on; the customer
excludes the rule for the app or the operator switches it back to observe.
A flood spread over more than five networks (easy within one IPv6
allocation) can still spend the app's whole budget, and requests past it
pass unchecked (`budget`); keeping it spent takes more than five networks
each sending its full share.

Rejected: refusing every over-budget check, app-wide budget included. A
flood across many networks would then refuse the app's real users along
with it, turning a check budget into a denial of service.

## Amendment 5 (2026-12-05): per-network share of the check slots

Amendment 4 holds under a real flood, with one gap. On the EC2 test box
(`TestEdgeWAFEmergencyNetworkBudget_E2E`, gatewayd-public in front) one /24
sent about 820 requests a second to one app with GM-0001 in block mode: 5,322
of them got 429, and all 20 Log4Shell requests from a second network were
blocked. But 20 of the flood's own requests (0.24%) skipped unchecked as
`account_share`: a check under its time share still queues for one of the
gateway's emergency slots (2 on 4 vCPU), and one that waits past the slot
wait passes, block rule or not. A flood's queued checks are what keep the
slots busy, so the flooding network is the one whose requests slip through,
and an exploit among them passes with them.

1. While every emergency slot is busy, a client network (as in amendment 4)
   may hold at most `EdgeWAFEmergencyNetworkSlotSharePercent` (25%, at
   least one) of them for an app. A check whose network already holds its
   share does not wait for a slot: it is a `network_budget` skip, refused
   with 429 while a block rule applies and passed unchecked under observe
   rules only, as in amendment 4. A free slot still goes to any check, so a
   network alone on a quiet gateway uses every slot.
2. A slot a check frees goes to a waiting check first (ADR-831 amendment
   16), so another network's check waits behind at most the flood's share,
   not its whole queue.

Measured the same way with the share: 5,339 of the flood's requests got
429, all 20 Log4Shell requests from the second network were blocked, and no
check was skipped unchecked (one run each; the box was otherwise idle).

Consequences: a network flooding while a block rule applies gets 429s as
soon as it holds its slot share instead of queueing, and other networks
keep their slots. A busy gateway can still skip a within-share network's
check as `busy` after the slot wait; that is the general overload case, not
one network's flood.
A legitimate network with many concurrent requests to one app (a large NAT)
gets 429s only while the gateway's slots are all busy and a block rule
applies; the remedies are amendment 4's.

Rejected: charging slot waiting to the network's time budget (the flood's
checks still queue and slip through until its budget runs out), and
refusing every `busy` skip while a block rule applies (real users of a busy
gateway would get 429s).

## Amendment 6 (2026-12-05): fair share under pressure

Amendment 4 left one way past a block rule: a flood spread over more than
five networks, each under its fifth of the app's budget, spends the whole
budget, and then every check of the app is skipped and passes unchecked
(`budget`), the flood's exploit and the app's other clients alike. The
fair-share choice was the user's (2026-12-05), over failing closed for the
whole app, borrowing a node-wide spare and passing, or only alerting.

1. Each app counts its active networks: those that asked for at least
   `EdgeWAFEmergencyActiveNetworkMinChecks` (20) emergency checks within
   the current `EdgeWAFEmergencyActiveNetworkWindow` (10 s) or the one
   before it. Windows sit on whole multiples of 10 s from the app's first
   check, so a network stops counting 10 to 20 s after it goes quiet.
2. While the app's budget is below
   `EdgeWAFEmergencyFairSharePressurePercent` (50%) of its burst, an active
   network's share is the app's rate, less what the networks below the
   minimum (point 3) asked for over the same windows and less
   `EdgeWAFEmergencyFairShareReservePercent` (10%) for the budget to
   recover, divided by the active networks; never more than amendment 4's
   fifth, with a burst of `EdgeWAFEmergencyFairShareBurstSeconds` (2)
   seconds of it. When the networks below the minimum alone ask for the
   rest, the active networks get nothing until the pressure ends. A network
   over its share is a `network_budget` skip as in amendment 4: refused
   with 429 while a block rule applies, passed unchecked with only observe
   rules. Refusals cost no check time, so the app's budget recovers and its
   light networks keep being checked.
3. A network below the minimum is neither counted nor held to the fair
   share: it keeps the fifth. Without the minimum, one request every 20 s
   from each of thousands of networks (cheap from an IPv6 /32, which holds
   65,536 /48s) would shrink every network's share, a real user's included,
   to one check every few seconds.
4. Outside pressure nothing changes: an app with many quiet visitors and
   one busy network keeps the fifth per network.
5. Counting is bounded per app (`EdgeWAFEmergencyActiveNetworksPerApp`,
   2,000 networks over both windows). Past it the app is saturated: a
   network it does not track counts as one more active network, so a flood
   cannot slip fresh networks under the fair share by filling the table.
   Apps idle for two windows are dropped once a window. Past 100,000
   networks or 10,000 apps in all, the app tracking the most networks is
   forgotten (its count restarts) rather than new networks going uncounted,
   so floods on a few apps cannot stop another app's networks from being
   counted.

In a simulation (`TestAdmitEmergencyFairShare`: ten networks at 40 ms/s
each and forty at 1 ms/s against the 250 ms/s budget) the light networks'
checks went from all skipped to all checked, and the app still checks close
to its whole rate.

Consequences: under a flood from many networks, the networks sending most
get 429s while a block rule applies, and the app's other clients stay
checked and served. One flood still spends the app's budget, and then
requests pass unchecked (`budget`) as before: one made only of networks
each sending under the minimum, about 1,100 networks at 2 req/s each to
ask for the shared 225 ms/s, which is traffic that looks like that many
real users. A botnet whose counted networks are so many that the share
drops below one check every few seconds, or one that saturates an app,
also gives 429s to the real users of that app who send enough to count
(or, saturated, who arrive from networks the app does not track);
excluding the rule for the app, or switching it to observe, are the
remedies, as in amendment 4.

Emergency checks also read as raw text (`REQUEST_BODY`) every body they
do not parse as JSON, a form or multipart: an XML body, rather than
through Coraza's XML parser, which drops every value of a body with a
single syntax error, and a body under a Content-Type no parser claims
(`text/plain`, `application/octet-stream`, none). GM-0001 and GM-0003
target it. Customers' `kind=waf` rules keep CRS's parsing.

Rejected: failing closed for the whole app (a distributed flood becomes an
outage for every user), borrowing from a node-wide spare and then passing
(raises the bar but still passes once the spare is gone), and alerting only.

## Amendment 7 (2026-12-05): the whole body, up to 64 KiB

A phase-2 rule saw only the body prefix `kind=waf` rules score in-path
(ADR-831 amendment 22): the first `EdgeWAFMaxInlineBodyFields` (12) JSON
values or form fields within `EdgeWAFMaxInlineBodyBytes` (2 KiB). That bound
was set by CRS's cost, which grows with every rule times every field. An
exploit put after 2 KiB of padding, or in the 13th field, passed every
emergency rule.

1. Where a phase-2 emergency rule applies, the gateway reads up to
   `EdgeWAFEmergencyMaxBodyBytes` (64 KiB) of the body, under the same
   conditions and deadlines as the in-path body read of amendment 22, once
   per request; `kind=waf` rules still get their 2 KiB from the same bytes.
   The app receives the body unchanged.
2. The parsed check is unchanged: it scores the bounded prefix. When the
   body goes past that bound, the phase-2 rules also run over the body read,
   as one raw `REQUEST_BODY` value whatever its Content-Type (a second
   compiled set that forces the RAW processor). Only the body is given to
   that pass, so header and URI parts cannot match twice. Its cost is one
   value per rule however many fields the body has: on an M3 under load,
   about 0.04 ms for 4 KiB and 0.35 ms for 64 KiB with 5 or 50 rules
   (`BenchmarkCheckEmergencyRawPass`), charged to the app's emergency budget
   by measured time (the admission estimate is 0.01 ms per KiB).
3. Rules that read a body must target `REQUEST_BODY` and match its raw form
   (the transforms undo URL, JavaScript and HTML encoding). GM-0001, GM-0003
   and GM-0005 already did; GM-0002 now also looks for
   `class.module.classLoader.` after `&`, a quote or at the start of the
   raw body.

`TestCheckEmergencyRawPass` covers payloads in the 20th JSON field, after
10 KiB of padding, JSON-escaped deep in a body, in a late form field, a
Spring4Shell name after 40 fields or deep in JSON, and React2Shell after
padding: all seven passed before and are matched now. The false-positive
corpus is unchanged (0 of 37,188 benign requests).

Consequences: a body past 64 KiB is checked in its first 64 KiB only; an
exploit after that passes. The gateway holds up to 64 KiB of a request's
body before the app wakes where a phase-2 rule applies (admission reads the
body to the end anyway). Raising the parsed bound for emergency rules alone
was rejected: its cost grows with rules times fields, so a 64 KiB form of
short fields would cost tens of milliseconds a check.

## Amendment 8 (2026-12-06): IPv6 /32 cap and a gateway spare budget

Two floods amendment 6 left open:

- One IPv6 /32 holds 65,536 /48s, and free tunnel brokers hand /48s out
  from one /32, so a flood can use thousands of networks from one
  allocation.
- A flood made only of networks sending under the counting minimum
  (about 1,100 of them at 2 req/s) still spends the app's whole budget,
  and then every request passes unchecked.

1. While an app is under pressure (amendment 6), an IPv6 client's /32
   (`EdgeWAFEmergencyIPv6AggregatePrefixBits`) is also charged, at a fixed
   `EdgeWAFEmergencyIPv6AggregateNetworks` (4) networks' worth of the
   usual share: 200 ms/s with a 400 ms burst. A /32 over it gets the 429
   of amendment 4.
   - The /48 stays the network key, so outside pressure nothing changes.
   - The share is fixed, not the fair split, and the /32 is not tracked
     among the app's active networks. An IPv4 flood that puts the app
     under pressure leaves a /32 of real users four networks' worth, not a
     share that shrinks with the flood. The /32 neither dilutes the other
     networks' fair share nor uses the app's tracked-network slots.
   - The /32 budgets are in their own bounded map, so /32 keys do not
     hasten the network budgets' reset.
2. A check the app's own budget refuses runs on the gateway's spare
   budget (`EdgeWAFEmergencySpareMsPerSecond`, twice one app's rate). It
   is shared by every app on that gateway process (one per
   gatewayd-internal) and settled by measured time.
   - A sub-threshold flood then costs the gateway checking time instead of
     passing unchecked, up to the spare. The emergency slots still bound
     the CPU emergency checks take.
   - `gateway_waf_emergency_spare_checks_total{app}` counts the checks the
     spare paid for, so an operator sees which app spent it.
   - Amendment 6 rejected a spare as the remedy on its own; here it sits
     behind the fair share, which refuses counted networks first.

The tests:

- `TestAdmitEmergencyIPv6Aggregate` floods an app at about 450 ms/s from
  950 /48s of one /32, each under the counting minimum. It stays under
  1,000 networks so the app tracks them all rather than saturating.
  - The /32 is refused at its share, the app's budget never runs out, the
    spare is untouched and another client is always checked.
  - Without the cap the flood spends the app's budget and the spare.
- `TestAdmitEmergencyIPv6AggregateSparesRealUsers`: an IPv4 flood puts the
  app under pressure, and 300 /48s of one real /32 are never refused. The
  /32 stays out of the network table.
- `TestAdmitEmergencySparePool` floods at about 450 ms/s from 950 IPv4
  networks, each under the minimum.
  - Nothing skips for budget, and a light real client is always checked.
  - Without the spare, 7,924 flood checks and all of the client's skip.
  - Three apps flooded at once do run the spare out.

Consequences:

- Real users of one /32 can be refused while their app is under pressure
  with a block rule, if together they send over 200 ms/s of checks (about
  2,000 req/s), as a large app's traffic from one ISP or mobile carrier
  might. Excluding the rule for the app, or observe, are the remedies as
  in amendment 4.
- Sub-threshold floods on several apps of one gateway process share one
  spare. Past it their checks skip as before (`budget`), and
  `gateway_waf_emergency_spare_checks_total` shows which app spent it.
- Keying IPv6 by /32 at all times was rejected. Every customer of one
  ISP's /32 would share one network's fifth even with no flood.

## Amendment 9 (2026-12-08): score the body the app parses

A review against an Express app on prod (hpk account, all five rules in
observe) found four ways a body exploit passed every rule while the app
still parsed it:

- Express (body-parser) inflates `Content-Encoding: gzip`, `deflate` and
  `br`, but the gateway left a compressed body to the sampled check, so no
  in-path rule saw it.
- A UTF-8 byte order mark before a JSON body made Coraza's JSON parser drop
  every value; body-parser strips it.
- body-parser decodes a JSON body declared `charset=utf-16` (or any `utf-*`
  charset, little-endian when no BOM says otherwise). The rules saw the
  UTF-16 bytes, where `${jndi:` is spread out by zero bytes.
- GM-0001 and GM-0003 did not read argument names, so a lookup in a JSON
  key passed, and GM-0001 did not read multipart file names. Loggers record
  both.

1. Before the in-path check (`kind=waf` rules and emergency rules alike),
   the gateway decodes the body it read as the app's framework would:
   - it undoes up to `EdgeWAFInlineBodyMaxCodings` (2) content codings from
     gzip, x-gzip, deflate (zlib or raw) and br, last applied first. A body
     with any other coding (zstd, compress, an unknown token) or more
     codings is scored as sent: it used to be left to the sampled check,
     but an app that ignores Content-Encoding parses those bytes.
   - it decodes a declared non-ASCII charset into UTF-8, looking the name
     up as iconv-lite (Express, Koa) does, letters and digits only, so
     `UTF_16` and `utf 16le` are UTF-16 and `ucs2` is UTF-16LE: UTF-16 and UTF-32
     (endianness from the suffix, the BOM, or else from where the zero bytes
     fall in the first 100 units, as iconv-lite guesses, so a body cannot
     open in one byte order and pad in the other), UTF-7 and UTF-7-IMAP,
     and any other IANA charset such as EBCDIC. ASCII-
     compatible charsets (UTF-8, Latin-1, Windows-1252) pass unchanged; an
     unknown name is scored as sent.
   - it drops a UTF-8 BOM.
   - the result is cut at the same bound as the read (2 KiB for `kind=waf`,
     `EdgeWAFEmergencyMaxBodyBytes` for emergency rules) and marked
     truncated when cut, so a decompression bomb costs at most the bound.
     A complete body that does not decode (corrupt gzip, plain text
     declared `deflate`) is scored as sent; a compressed prefix that stops
     mid-stream is scored for what it yields.
   - where decompression or the charset changed the bytes, the bytes as
     sent are scored too, since not every app decodes what the headers
     declare: Go's and Python's JSON parsers ignore the charset, most
     frameworks do not inflate, and Go reads the RFC 2231 `charset*=` form
     Node ignores. Emergency rules scan them in the raw `REQUEST_BODY` pass
     of amendment 7, charged to the same estimate; `kind=waf` rules run a
     second in-path check when the first was clean. Otherwise plain ASCII
     declared `charset=utf-16le` would decode to CJK text and hide an
     exploit from an app that never decodes it.
   - the body is decoded once per request, at the largest bound inspected;
     `kind=waf`'s 2 KiB check reads a prefix of the emergency check's
     decoding.
   - brotli readers are pooled and at most one decode per processor runs
     at once; a decode that waits `EdgeWAFBodyDecodeWait` (20 ms) for a slot
     gives up and the body is scored as sent only, so one app's flood of
     brotli bodies cannot hold other apps' requests. A brotli stream chooses its own ring buffer from a few header
     bytes (up to 16 MiB, mostly untouched memory), so this bounds what
     crafted headers can hold at once rather than per request.
   The app still receives the bytes the client sent.
2. GM-0001 now also targets `ARGS_NAMES|FILES`, and GM-0003
   `ARGS_NAMES`. Operators pick this up with `gregalectl waf-emergency add
   --from-library --replace` once the release is out.

`TestDecodeWAFBody`, `TestApplyWAFEmergencyDecodesBody` and the new
`TestEmergencyLibrary` cases (JSON key, nested key, multipart file name,
Text4Shell key) cover the four. The false-positive corpus is unchanged
(0 of 37,188 benign requests); GM-0001 still catches 74 of 75 CRS
Log4Shell attacks.

Consequences: the gateway spends inflation time before the check, bounded
by the read bound: it never produces more than the bound. A decoded body
costs a second scan of the bytes as sent. A crafted brotli header can still
make one decode allocate up to 16 MiB, and decode time is not charged to (amendment 10 bounds and charges it)
the app's check budget (it is bounded by the output bound and the slots);
lowering the stream's window was
rejected, since it changes which distances read the static dictionary
once the ring buffer fills the window, and so what the check sees.

The match counts behind `gregale edge rule emergency list` and the operator
report now count a counter series born inside the window
(`promql.CounterIncrease`): `increase()` starts from a series' first
sample, so an app's first match of a rule showed 0. A series with a sample
in the hour before the window is not new, so a scrape gap does not count a
long-lived counter at its lifetime value; a gap of over an hour still
would.
The sampled off-path check is unchanged. A body in an encoding the app
decodes but the gateway does not (zstd, where an app inflates it itself,
or a framework-specific charset) still passes in-path.

## Amendment 10 (2026-12-10): bound and charge body decoding

Context: amendment 9 left decode time uncharged, on the view that the
output bound and the slots bound it. Measured, they do not: a brotli
decoder fills its ring buffer before it yields output, so the cost follows
the window the stream declares, not the output read. A 14-byte stream
declaring a 16 MiB window took ~44–51 ms of CPU to yield its first 64 KiB
(4 MiB window: ~7 ms; 1 MiB: ~1.7 ms; gzip and deflate bombs ~0.04 ms;
`BenchmarkDecodeWAFBody`). With one decode slot per processor, a few
hundred tiny requests a second would hold every core of a gateway. Only
apps with `edge_waf_inline_body` decode bodies, so this blocked widening
that flag rather than being open on prod.

Decision (user, 2026-12-10: cap the window and charge):

- The gateway reads the window from the brotli stream header (RFC 7932
  section 9.1) and decodes only streams whose window is at most
  `api.EdgeWAFBodyBrotliMaxWindowBits` (22, 4 MiB, the brotli CLI and Go
  writer default). A larger window, the large-window extension or an empty
  stream is not decoded: the body is scored as sent, as for a coding the
  gateway does not know.
- A body is decoded only after the budget of the check that asked for it
  admits it, and the measured decode time is charged to that budget:
  the app's kind=waf budget for a kind=waf check, and for an emergency
  check the app's emergency budget (or the spare) and the client network's
  share. A check whose budget is spent scores the body as sent; the check
  itself is then skipped or refused as before. The body is still decoded
  once per request, charged to the first check that decodes it.

Consequences: the bomb above is refused in ~1 µs, and the worst decode the
gateway runs costs ~7.5 ms, charged to the sender's budget and network
share. An exploit in a brotli body with a window over 4 MiB, sent to an app
that inflates brotli request bodies itself, is scored only as sent. Tests:
`TestBrotliWindowBits`, `TestDecodeWAFBrotliWindowBound`,
`TestWAFInlineBodyDecodeBudget` (pkg/gateway), `TestDecodeBudgets`
(pkg/edgewaf).

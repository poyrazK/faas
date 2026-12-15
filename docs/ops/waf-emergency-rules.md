# WAF emergency rules

Platform WAF rules for a new exploit, checked in-path on every gateway for
every app before the app's own rules (ADR-20261202210153). Use them for a
virtual patch while customers upgrade. They are not a place for tuning or
for one customer's traffic.

## Playbook: a new CVE

Aim to have a rule in observe the day a widely exploited CVE is public, and
in block once its matches are understood.

1. **Decide it is ours.** It is remotely exploitable over HTTP in a
   framework or library Gregale apps run, and the exploit has a request pattern a
   regular expression can match without matching ordinary traffic. If the
   pattern is "any request to this path", a rule would block real users:
   tell the affected customers to upgrade instead.
2. **Library first.** `gregalectl waf-emergency library` lists the CVEs
   already covered. If it is there, go to step 6.
3. **Write the rule** (below) from the public exploit and its known
   variants: the advisory, the vendor's patch diff, public proof-of-concept
   code and scanner templates. Take the next free GM number.
4. **Test it in the library.** Add it to `pkg/edgewaf/emergency_library.json`
   in observe, with exploit and benign samples in `TestEmergencyLibrary`
   (each encoding the exploit allows: URL, JSON, form, multipart, headers),
   then run the false-positive corpora
   (`deploy/waf-emergency/README.md`). Zero benign matches, every exploit
   sample matched.
5. **Land it.** A small PR with the rule, its tests and its README row. An
   urgent rule need not wait for the PR: `gregalectl waf-emergency add
   --id ... --rule-file ...` with the tested text, then land the PR so the
   library matches what runs.
6. **Observe** (step 1 of "Roll it out"), with a `gregalectl` built from a
   commit that has the rule: `add --from-library GM-00NN`.
7. **Watch for 24 hours or more** (`stats`). Open the examples of every
   `possible_false_positive` app. Narrow the rule (back to step 4,
   `add --from-library ... --replace`) or exclude it for that app.
8. **Block** once the only matches are attacks. Tell affected customers
   which rule blocks what, and that they should still upgrade.
9. **Retire** the rule (`remove`) once the CVE is patched in the runtimes
   and images Gregale builds and customers have had time to upgrade: each
   active rule adds latency to every request.

## Write the rule

When the CVE is already in the library (Log4Shell, Spring4Shell,
Text4Shell, the Next.js middleware bypass, React Server Components), skip to
"Roll it out" and add it by id: `gregalectl waf-emergency library` lists the
rules shipped in the binary, and `deploy/waf-emergency/README.md` says what
each matches and what to watch for.

One SecLang `SecRule` per rule (a chain counts as one):

- its `id` is 10000 plus the GM number (`GM-0042` → `id:10042`);
- `phase:1` (headers, URI) or `phase:2` (also the body: parsed, its first 12
  JSON values or form fields within 2 KiB; past that, the whole body up to
  64 KiB as one raw `REQUEST_BODY` value, so target `REQUEST_BODY` as well
  as `ARGS` and write the regex to match the raw form; target `ARGS_NAMES`
  too when the payload works in a key, and `FILES` for upload file names).
  The gateway first undoes gzip, deflate and br, a declared UTF-16, UTF-32,
  UTF-7 or other non-ASCII charset and a UTF-8 BOM, as Express does
  (ADR-20261202210153 amendment 9), so rules see the body the app parses;
  a br stream with a window over 4 MiB is only scanned as sent, and decode
  time counts against the app's and the client network's budget
  (amendment 10);
- metadata, transforms and `chain` only. No `deny`, `block`, `ctl`,
  `setvar`, `nolog` or file operators: the rule's mode decides what a match
  does;
- variables unquoted, the operator and the action list each in double
  quotes, and no backslash or double quote inside the action list (Coraza
  and the frame check read escapes there differently, so they are refused).

A phase-2 rule sees the body only for accounts where `edge_waf_inline_body`
is released, and only for apps that have not excluded it.

```
SecRule REQUEST_HEADERS|REQUEST_URI|ARGS "@rx (?i)\$\{jndi:" \
  "id:10001,phase:2,t:none,t:urlDecodeUni,t:lowercase,msg:'JNDI lookup'"
```

Write rules with `gregalectl waf-emergency`, not `gregalectl config set`:
apid checks each rule's frame but cannot compile SecLang, so a set with a
bad regular expression written another way is stored and every gateway
refuses it (customers keep seeing the rules the gateways still run, from
their apply receipts). Check it compiles before writing anything:

```
gregalectl waf-emergency check --id GM-0001 --rule-file log4shell.conf
```

Gregale's traffic is too small for observe alone to show a rule's false
positives. Before adding a new or changed rule, run it through the benign
corpora (`deploy/waf-emergency/README.md`, "False-positive corpus check"):
CSIC 2010, the CRS regression tests, pasted code and config, and React's
own server-action encoding. A rule that matches any of them needs narrowing
first.

## Roll it out

1. Add it in observe. A library rule:
   `gregalectl waf-emergency add --from-library GM-0001 --reason "..." --yes`.
   A new one:
   `gregalectl waf-emergency add --id GM-0006 --title "..." --reference CVE-... --rule-file new.conf --reason "..." --yes`
2. Watch it: `gregalectl waf-emergency stats --id GM-0001 [--window 24h]`
   lists its matches by action, the apps it matched most and a hint for
   each from its sampled events: `likely_attack` (mostly clients that hit
   many paths, as scanners do), `possible_false_positive` (many clients on
   many networks over hours, none dominant: it looks like the app's real
   traffic) or `review`. Open the examples of every
   `possible_false_positive` app (the app's WAF review) before blocking.
   The first line also gives the check's skips by reason and its p95.
3. Block: `gregalectl waf-emergency mode --id GM-0001 --mode block --reason "..." --yes`.
4. Kill switch: `--mode off` stops the rule within seconds and keeps it in
   the set. `remove` deletes it.

Every write compiles the whole set first, `off` rules included, and is
stored with the version it read. A gateway that cannot compile a value keeps
its previous set (just after a restart: the newest earlier version that
compiles) and reports a failed apply that starts `[running vK]`;
`gregalectl config show --key edge_waf_emergency_rules` shows the status. A
gateway with `FAAS_EDGE_WAF_INLINE_DISABLED=1` reports every version failed
with `[running v0]`.

## Cost

Emergency checks have their own check slots on each gateway (half the
`kind=waf` in-path slots rounded up, at least two, in a pool of their own; under a flood
of both kinds the checks can hold every processor) and their own
budget per app (250 ms of checking a second), apart from the slots and budget
of apps' `kind=waf` rules, so a flood of emergency checks never takes an app's own
WAF rule's slots or budget. A check that cannot get a slot or budget lets the request
through and counts `gateway_waf_emergency_checks_total{outcome="skipped"}`;
`gateway_waf_emergency_skips_total{app,reason}` says why (`budget`,
`network_budget`, `busy` or `account_share`).

Each client network (/24, IPv6 /48) gets a fifth of its app's budget (50 ms
a second), so one network's flood leaves the app's other clients checked.
While every emergency slot is busy it may also hold at most a quarter of the
slots (at least one) for the app; its further checks do not queue
(ADR-20261202210153 amendment 5), so a flood's checks cannot queue for a
slot and pass unchecked after the slot wait. Both count
as `network_budget`. While a block rule applies to the app, a network over
its share gets 429
`waf_emergency_network_limited` with `Retry-After: 1` instead of passing
unchecked (`outcome="refused"`); with only observe rules it passes. A
customer whose own backend sends thousands of requests a second from one
/24 sees those 429s during a block rollout: exclude the rule for that app or
switch it back to observe. Once an app has spent half its budget, each
network that sent at least 20 checks in a 10 s window gets an equal part of
90% of the app's rate, less what the networks sending less asked for
(amendment 6), so a flood spread over many networks is refused network by
network and the app's lighter clients stay checked; a network sending less
keeps its fifth. While the app is under pressure, an IPv6 client's /32 is
also held to four networks' usual share (200 ms a second), so a flood
spread over one /32's /48s is refused like one from four networks
(amendment 8). A flood made entirely of networks sending under that (about
1,100 of them at 2 req/s) can still spend the app's whole budget; its
checks then run on the gateway's spare budget (500 ms a second, shared by
every app on that gatewayd-internal process), and only past that do
requests pass unchecked (`budget`).
`gateway_waf_emergency_spare_checks_total{app}` counts the checks the spare
paid for: the app it names is the one spending it.
`gatewayd_waf_emergency_exclusion_read_failures_total` counts failed reads of
an app's exclusions; the gateway then serves the app as last read, within the
stale window.
`gateway_waf_emergency_check_seconds` is the latency the check adds. It
grows with the number of active rules, a few microseconds per rule per
request: with 50 rules on the 4-vCPU test box the in-path check is about
0.19 ms at the median and 0.4–0.6 ms at p95 up to 250 req/s
(`TestEdgeWAFInlineLoad_E2E` with `FAAS_E2E_WAF_LOAD_EMERGENCY=50`). Keep
the active set small: retire a rule once its CVE is patched upstream. `FAAS_EDGE_WAF_INLINE_DISABLED=1` on a
gateway turns these checks off with the other in-path WAF checks.

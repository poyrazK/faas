# ADR-20270101150000 · Package firewall: rules for what a sandbox may install

- **Status:** proposed (owner decisions, 2027-01-01: known malware is blocked for every account after a report-only period; the age rule is opt-in with 3 days suggested and per-package exceptions; a failed check uses the last good list, and an unknown age is refused only under the age rule; everything is on all plans). Nothing is switched on.
- **Date:** 2027-01-01
- **Builds on:** ADR-20261208174206 (`agentproxyd` terminates TLS for a session's brokered hosts), ADR-20261224200000 §3 and §7 (request rules, and the marker older nodes refuse), ADR-20261210094342 (live network updates)

## Context

An agent in a sandbox installs packages nobody looked at. Most attacks on npm and PyPI are a new package with a name like a known one, or a new version of a good package published with a stolen token. Most are found and reported within days. Gregale can open and close hosts for a session, and limit requests by method and path, but has no rule that knows what a package or a version is.

## Decision

### 1. Where it runs

- In `agentproxyd`, which sandbox traffic already leaves through. It terminates TLS for the registry hosts as it does for a brokered host. npm, pnpm, yarn, bun, pip, uv and poetry need no configuration, and code in the sandbox cannot turn it off.
- The hosts are `registry.npmjs.org`, `registry.npmjs.com`, `registry.yarnpkg.com`, `pypi.org` and `files.pythonhosted.org`.
- Alternative not taken: a registry of our own that package managers are pointed at. A lockfile names the public registry's URLs, and any command can name another registry, so it would be a default, not a rule.

### 2. The policy

```json
{"packages": {"malware": "block", "min_age_days": 3, "age_exempt": ["npm:@acme/ui"], "deny": ["pypi:example@1.2"]}}
```

- `malware` is `off`, `report` or `block`. `report` records what `block` would refuse and changes nothing.
- `min_age_days` (0 to 90) refuses versions published less than that many days ago, and versions whose publish time is not known. 0, the default, is no age rule.
- `age_exempt` skips the age rule only. It never lets malware through.
- `deny` refuses a package or one version. At most 200 entries in each list. A version is written in full: a tag or a range (`@latest`, `@4`) is refused, since it would match nothing.

### 3. What is checked

- **The index.** Refused versions are removed from the package's index, so an install that gives a range resolves to the newest version allowed. `latest` moves to the highest remaining release that is not above it; other tags on a removed version go. npm prints a notice that says how many versions were hidden and why. A package with no version left is a 403 that says why.
- **The download.** Every package file is checked again by name and version, because an install from a lockfile never asks for the index.
- **The age of a download** is the time the session's own index request gave, or else the file's `Last-Modified`. In 56 files sampled on 2027-01-01 it was never earlier than the publish time, and equal to it for recent ones. Registries sometimes store old files again, which makes one look new. A lockfile install can then be refused for `min_age_days` after that; an exception or an install that reads the index gets past it.
- PyPI's index is always asked for as JSON, since its HTML has no upload times. A client that asked for HTML gets the HTML page made from it.
- A request whose package cannot be told (a path the registry could read in two ways, an unknown file type) is refused when a rule can refuse anything.
- A hidden version is recorded apart from a stopped install: one install of `vite` under the age rule hid versions of over 40 packages and stopped nothing.
- Only `GET` and `HEAD` are checked. Publishing and `npm audit` are not touched.
- The age rule needs npm's full index instead of the short one, which for the largest packages is tens of MB (26 MB and 3 s for `npm` itself).
- An index is read and changed only when the age rule is on or a rule names the package. All others stream through.

### 4. The malware list

- The source is OpenSSF's malicious-packages (Apache-2.0) as OSV exports it: on 2027-01-01 about 226,500 npm and 12,400 PyPI reports. Nothing about a customer's installs is sent to anyone.
- A timer on each gateway's host (`faas-malware-list.timer`, every half hour) keeps the list in a file, apart from `agentproxyd`: the first run unpacks a large archive, and the proxy's 1 GiB is every session's web egress. The proxy reads the file when it changes. A refresh reads OSV's index of changes and fetches only changed reports; the first one reads the archive (226 MB for npm).
- A failed refresh keeps the last good list, and so does a source that has lost more than half of its npm or of its PyPI reports. `FaasAgentEgressMalwareListStale` fires when the list is over 24 hours old, and `FaasAgentEgressMalwareListMissing` when sandboxes with a malware rule use a gateway that has none.
- Each request is checked against the list of that moment, so a connection kept open does not keep an old list.
- Before the first list is loaded, malware rules match nothing. `deny` and the age rule do not depend on the list.

### 5. Every session, not only those with credentials

- Seeing package names needs TLS to be terminated, so each `web` and `registries` session needs a session CA its guest trusts, limited to the registry hosts. Today only a session with credentials has one. The policy travels in the same sealed set, so forks, live updates and trust in the guest work as they do for credentials.
- A node that does not know the policy must refuse the set rather than drop the rules: a marker as in ADR-20261224200000 §7, with a feature of its own (`package_rules`). The gateway also answers whether it took them, and vmmd fails closed if it did not.
- The policy is part of the broker spec, so a changed policy cuts the session's open connections to the registries, and a hand-off passes it on. Port 80 to the registries is closed when a rule can refuse anything.

- **Who decides.** A session's rules are the account's with its own on top, which can be stricter and never weaker: a later mode, a higher age, more denied packages, fewer exemptions. The platform's default mode applies only where the account named none, and a session may go below it. Sessions opened by an agent's tools take the account's rules. Live sessions and forks keep the rules they started with.
- apid cannot open a sealed set, so a change of the rules of a session with credentials needs the credentials given again. New credentials keep the rules.
- **Docker.** Containers in a session's Docker Engine do not trust its CA, so a package install in one fails on TLS until the image or the run mounts `/etc/gregale/egress-ca.pem`. Rules an account or session asks for apply there all the same; the platform's default does not.
- A tool version starts with its source's rules while the source has no credential. A source given credentials after the publish passes on neither them nor the rules.
- A `browse` task and the platform's own sessions have no rules: they install nothing a customer chose.

### 6. Rollout

1. The rules and the list sync, as a package nothing calls. **Built.**
2. `agentproxyd`: policy in the registration, the list's refresh, metrics and a log line per refusal. **Built**, with the timer off behind `faas_agentproxyd_malware_list`; no session has a policy yet.
3. apid and vmmd: `packages` on sandbox create and network update, an account policy (`/v1/sandbox-package-policy`), the CA for every session with a rule, CLI and TypeScript SDK. **Built**, behind `faas_sandbox_package_rules` (off).
   - Before step 4: vmmd ends a session with a sealed set when it restarts, since the set is not in its journal. With rules for every account each vmmd release would end every networked session, so vmmd must first adopt sessions whose set holds no credential.
4. `malware: report` for every account. Look at every match for false ones, and at installs that fail on TLS.
5. `malware: block` for every account, announced first.
6. A shared cache of public packages. Then app builds, hosted agent runs, and other registries.

## Consequences

- It stops malware that has been reported, and with the age rule most that has not been yet. It does not inspect what a package contains.
- **Ways round it:** a git dependency, a URL to another host, another registry or mirror, `curl | sh`. A customer who wants the rule to hold closes those hosts with the session's network policy. The `registries` mode leaves GitHub open.
- A client that pins certificates or brings its own trust store fails on the five hosts. That is why report mode comes first: it terminates TLS too, and shows this before anything is blocked.
- The gateway holds an index in memory while it filters and sends it, without copying it: at most 64 MiB each, 256 MiB in all and 128 MiB for one account. The room is taken before the index is read, from its `Content-Length`. An index that finds none in 10 seconds is a 503, which package managers retry, and so is one the registry does not send to its end. One that a slow client has not read in two minutes is dropped.
- Turning the list on for a node changes its proxy's unit, which restarts the proxy and cuts open agent connections once.
- The gateway sees the registry requests, tokens for private packages included, of sessions it only passed through before. They are not logged, and the cache of step 6 must never hold a response to a request with credentials.

## Verification

Unit tests cover names, versions, indexes, downloads and the list sync. On 2027-01-01 npm 11 and pip ran against the live registries and the live list through a local proxy (plain HTTP, not `agentproxyd`): `flatmap-stream` was refused with the reason in npm's output; with a 30-day rule `npm install vite` and `pip download boto3` took older versions, and the file of a newer `postcss` was refused. The first sync took 54 s, the next 3 s, and the process used 386 MB after both, the archive read included.

`TestMetalAgentEgressGatewayPackageRules` passed on 2027-01-01 on a Linux host: npm 10, pnpm 9, yarn 1, bun 1.5, pip, uv 0.14 and poetry 2.5 in the agent VM's network namespace, through the real `agentproxyd` and the gateway's nftables rules, to the live registries, trusting the session CA through the variables guest-init sets. Each installed an allowed package, took a version older than the 30-day rule, and was refused a denied package, one on the malware list, and a denied file from a lockfile (for pip, a requirement that is a URL). npm shows the reason; pip and poetry only say that no version was found.

Not yet run: the same inside a microVM admitted by apid (`TestSandboxPackageRules` in `tests/journeys`, after a release with the switch on). It is due before step 4.

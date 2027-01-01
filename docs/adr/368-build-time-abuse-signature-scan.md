# ADR-368 · Build-time abuse signature scan

- **Status:** accepted
- **Date:** 2026-09-29
- **Relates to:** ADR-361 (tenant egress hardening), ADR-101 (image-layer secret scan), ADR-075 (per-deploy grype scan)
- **Context:** ADR-361 limits what a guest can reach and detects scanning and floods at runtime. By the time runtime detection fires, the abuse has already left the platform's egress address. Most abuse on free compute is not sophisticated: an unmodified XMRig release, a masscan binary, or an npm package that drops a miner. The existing post-build scans are the wrong shape to catch these. The secret scan reads only text files up to 1 MiB and skips `node_modules`, where malicious packages live. The grype scan looks up known CVEs, not tools.
- **Decision:**
  1. **Where it runs.** imaged runs a signature scan (`pkg/abusescan`) over the staged app layer on every image deploy. It reuses the staging the secret scan already does (`runDeployLayerScans`), so the layer is mounted once. Sidecars stage the same app layer in the current pipeline and are covered by that pass.
  2. **What it reads.** Every regular file up to 64 MiB, binaries and `node_modules` included. Media, font and archive formats are skipped by extension, because their contents cannot be matched without unpacking. The per-image budget is 2 GiB; hitting it is logged as truncated. Symlinks are not followed. Files are read in 4 MiB chunks that overlap by the longest pattern, so a match across a boundary is still seen.
  3. **Rules.** Each rule is a case-insensitive "all of these, and at least N of those" string match on distinctive markers the real tools embed: option names, protocol methods, Go module paths. A renamed binary still matches.
     - **Block** (fails the deploy with `image_abuse_detected` and names the rule and file):
       - `miner-xmrig`: the `xmrig` marker plus an algorithm, stratum or donate marker;
       - `miner-stratum`: two stratum protocol markers;
       - `scanner-masscan`, `scanner-zmap`: the tool name plus two of its options;
       - `flood-hping3`, `flood-mhddos`.
     - **Flag** (audit event and metric only, for operator review):
       - `miner-pool-domain`: a known pool domain, which a mining dashboard could legitimately contain;
       - `proxy-server`: the Go module paths of gost, frp, chisel, xray, v2ray and shadowsocks. These have legitimate uses, but a free proxy farm is a common abuse pattern.
     A single generic word ("xmrig" in a README, one "stratum+tcp://" in a dashboard) never blocks on its own.
  4. **Signals.** Every finding is written as a `deployment.abuse_scan` audit event (account, app, deployment, digest, findings) and counted in `imaged_abuse_scan_findings_total{category,action}`. `FaasImageAbuseBlocked` pages on any blocking finding; `FaasImageAbuseFlagged` warns on flagged ones. A blocking finding does not place the ADR-361 account hold by itself: the operator decides after review, and runtime detection holds repeat offenders.
  5. **Failure posture.** A walk error is logged and does not fail the deploy, the same as the secret scan. Only a rule match does.
- **Consequences:**
  - An unmodified miner, mass scanner or flood tool never reaches a VM.
  - The scan adds one read pass over the app layer per deploy, bounded at 2 GiB.
  - Packed, encrypted or downloaded-at-runtime payloads evade it. That is expected; ADR-361's runtime controls (default-deny egress, fan-out and flood detection, the account hold) remain the backstop.
  - Function deploys (`buildFunctionLayer`) are not scanned yet.
  - Rules live in code; updating them is a normal PR.
- **Rejected alternatives:**
  - **ClamAV or YARA.** Both add a host daemon or cgo dependency on every node and signature-update plumbing, for the small set of tools that matter here.
  - **Hash lists of known binaries.** One rebuild evades them.
  - **Scanning inside the builder VM.** The builder runs tenant code and cannot be trusted to report on it.

## Amendment 1 (2026-12-28): phishing kits

An app that serves another company's sign-in page from its own `gregale.app`
address passed the scan, which had no rule for phishing. Three blocking rules in
a new `phishing` category cover this kind of kit:

- `phishing-phishlet`: an evilginx phishlet, or the evilginx binary, which
  embeds the same keys.
- `phishing-login-relay`: code that replaces a Google or Microsoft sign-in host
  with another value, in a file that also drops the `content-security-policy`
  header. Relays do both, so that the copied page works at their own address.
  It recognises the usual JavaScript, Python, Go and nginx ways of writing each.
  An app that shows Google's sign-in button, tidies up an issuer address or sets
  its own policy does not match.
- `phishing-login-capture`: a script that hooks the buttons of Google's sign-in
  page, reads its cookies, and has two ways of collecting or sending data, one of
  them a call that sends it from the page. A browser test that signs in to Google
  and saves the session does not match.

A kit's Dockerfile can copy only the relay and its script into the image and
leave the phishlet out, so the phishlet rule alone is not enough.

To keep the scan fast, a rule's "at least N of those" strings are now searched
only in files where all of its "all of these" strings were found. Such a file is
read a second time. The code forms of the last two rules are searched only near
the host, header or call they concern, and in at most 64 MiB of text per image; an image
that reaches that limit is logged as truncated.

Limits: a relay passes when it keeps the provider's host in a variable, or when it
rewrites the host in one file and drops the header in another. So does a static
copy of a sign-in page, which has no strings of its own to match. A file that
prints a complete kit, such as an article about one, is blocked.

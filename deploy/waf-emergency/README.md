# WAF emergency rule library

`pkg/edgewaf/emergency_library.json` holds ready rules for widely exploited
CVEs, in the `edge_waf_emergency_rules` format (ADR-20261202210153). It is
embedded in `gregalectl`. None of them is pushed anywhere by default: an
operator adds one by its id when its CVE matters to customers, in observe
first (`docs/ops/waf-emergency-rules.md`). `pkg/edgewaf`'s
`TestEmergencyLibrary` checks each rule compiles, matches its public exploit
and leaves ordinary traffic alone; the WAF load test
(`FAAS_E2E_WAF_LOAD_EMERGENCY`) loads them too.

```
gregalectl waf-emergency library                  # ids, CVEs, titles
gregalectl waf-emergency library --id GM-0004     # the SecRule
gregalectl waf-emergency add --from-library GM-0004 --reason "CVE-2025-29927 virtual patch" --yes
```

`add --from-library` writes the library's id, title, reference and rule
text, in observe unless `--mode` says otherwise; `--replace` swaps an older
copy already in the set for this binary's. The text is the one in the
`gregalectl` binary you run, so build it from the commit whose library you
mean to add.

| Id | CVE | Matches | Watch for |
|----|-----|---------|-----------|
| GM-0001 | CVE-2021-44228 Log4Shell | `${jndi:`, or `$}{jndi:` (a default ending in `$`, `${x:-$}{jndi:`), or a `${` nested within 20 characters whose inner `${` is a Log4j lookup (`${lower:`, `${::-`, `${env:NAME`…) or a short default (`${x:-j}`) followed by another `${` or by `ndi:`-style letters and a colon, in the URI, headers, cookies, arguments, argument names (JSON keys included), upload file names or a body no JSON, form or multipart parser claims, such as XML (read as raw text, so malformed XML cannot hide a value), after URL, JavaScript (`\u007B`) and HTML-entity (`&lbrace;`) decoding | very deep obfuscation (nesting past 20 characters) is missed; a phase-2 body is seen only where `edge_waf_inline_body` is released |
| GM-0002 | CVE-2022-22965 Spring4Shell | an argument named `class.module.classLoader.…`, or that name after `&`, a quote or at the start of a body read raw | none expected |
| GM-0003 | CVE-2022-42889 Text4Shell | `${script:`, `${dns:`, `$}{script:`-style defaults (as GM-0001) or `${url:<charset>:<scheme>:` (a scheme Java opens: http, https, file, ftp, jar, netdoc, mailto, gopher, jrt, ldap, rmi, dns) in the URI, headers (cookies included), arguments, argument names or raw body (XML and other unparsed types), decoded like GM-0001 | none expected: Spring `${url:default}` placeholders and Grafana `${url:raw}` variables do not match |
| GM-0004 | CVE-2025-29927 Next.js middleware bypass | any `x-middleware-subrequest` header from a client | Next.js before 15.2.3 / 14.2.25 adds this header to every `fetch` its middleware makes (patched releases do not), so a Gregale app called from an unpatched Next.js app's middleware matches: check matches by app before blocking |
| GM-0005 | CVE-2025-55182 React Server Components | a flight reference with `__proto__` or `constructor:constructor` at any path segment, or `constructor` as its first (`$1:__proto__`, `$1:a:constructor:constructor`, `$1:constructor`), in a form or body (text/plain server actions included), also after JavaScript (`\u0024`) decoding; React's escaped strings (`$$1:…`) do not match | a single `constructor` deeper in a path (`$0:0:a:constructor`, how React refers to an own key of that name) does not match, and reaches only a constructor, not `Function`; phase 2: it sees bodies only where `edge_waf_inline_body` is released |

Add a rule with the next free GM number, an exploit sample and benign
samples in `TestEmergencyLibrary`, and mode `observe`.

## False-positive corpus check

Gregale's own traffic is too small to judge a rule by watching it in
observe, so check a new or changed rule against large benign corpora first.
`scripts/waf-fp-corpus` writes them as JSONL and
`TestEmergencyLibraryCorpus` runs every request through the library: a
benign request that matches fails, labelled attacks report the share their
rule caught.

```
python3 scripts/waf-fp-corpus/convert.py csic normalTrafficTraining.txt > csic.jsonl   # CSIC 2010, 36,000 requests
python3 scripts/waf-fp-corpus/convert.py crs coreruleset/tests/regression/tests > crs.jsonl  # OWASP CRS regression tests
python3 scripts/waf-fp-corpus/modern.py > modern.jsonl   # pasted code and config, framework wire formats
node scripts/waf-fp-corpus/react.mjs <dir with react-server-dom-webpack installed> > react.jsonl
FAAS_WAF_FP_CORPUS=csic.jsonl,crs.jsonl,modern.jsonl,react.jsonl go test -run 'TestEmergencyLibraryCorpus$' -v ./pkg/edgewaf
```

`FAAS_WAF_EMERGENCY_LIBRARY=candidate.json` checks a candidate rule set
instead. CSIC's normal traffic is `normalTrafficTraining.txt` from the CSIC
2010 HTTP dataset; the CRS tests are `tests/regression/tests` in
github.com/coreruleset/coreruleset. CRS tests that expect a rule not to fire
count as benign; positive tests of CRS 944150–944152 are Log4Shell attacks
GM-0001 should catch; other attacks are only listed.

Result on 2026-12-05 (CRS at 21a3cd8): 0 of 37,188 benign requests match
(CSIC 36,000, CRS 1,087, modern 87, React 14); GM-0001 catches 74 of 75 CRS
Log4Shell tests, missing only one that is not an exploit (66 before XML
bodies and `$}{jndi:` defaults were covered). Before this check GM-0001 matched
pasted shell, Compose, Makefile, JavaScript and Spring text and caught 30 of
75; GM-0003 matched Spring and Grafana `${url:` text.

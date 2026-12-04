# WAF emergency rule library

`library.json` holds ready rules for widely exploited CVEs, in the
`edge_waf_emergency_rules` format (ADR-20261202210153). None of them is
pushed anywhere by default: an operator adds one with `gregalectl
waf-emergency add` when its CVE matters to customers, in observe first
(`docs/ops/waf-emergency-rules.md`). `pkg/edgewaf`'s `TestEmergencyLibrary`
checks each rule compiles, matches its public exploit and leaves ordinary
traffic alone; the WAF load test (`FAAS_E2E_WAF_LOAD_EMERGENCY`) loads them
too.

Take a rule out to a file and check it:

```
jq -r '.rules[] | select(.id == "GM-0004") | .rule' deploy/waf-emergency/library.json > gm-0004.conf
gregalectl waf-emergency check --id GM-0004 --rule-file gm-0004.conf
```

| Id | CVE | Matches | Watch for |
|----|-----|---------|-----------|
| GM-0001 | CVE-2021-44228 Log4Shell | `${jndi:` or a nested `${…${` lookup in the URI, headers, cookies or arguments | apps that echo shell or template text in query strings |
| GM-0002 | CVE-2022-22965 Spring4Shell | an argument named `class.module.classLoader.…` | none expected |
| GM-0003 | CVE-2022-42889 Text4Shell | `${script:`, `${dns:` or `${url:` in the URI, headers or arguments | none expected |
| GM-0004 | CVE-2025-29927 Next.js middleware bypass | any `x-middleware-subrequest` header from a client | a Next.js app's middleware that `fetch`es another Gregale app sends this header: check matches by app before blocking |
| GM-0005 | CVE-2025-55182 React Server Components | a flight reference into `__proto__` or `constructor` (`$1:__proto__`) in a form or body | phase 2: sees bodies only where `edge_waf_inline_body` is released |

Add a rule with the next free GM number, an exploit sample and benign
samples in `TestEmergencyLibrary`, and mode `observe`.

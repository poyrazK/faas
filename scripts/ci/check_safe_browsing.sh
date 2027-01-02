#!/usr/bin/env bash
# Ask Google's Safe Browsing site status whether our domains are flagged. A
# flag makes Chrome, Firefox and Safari show a full-page warning on every host
# under the domain, so one phishing app takes every customer app with it.
#
#   check_safe_browsing.sh [domain...]     (default: gregale.app gregale.dev)
#
# Exits 0 when no domain is flagged, 1 when one is, 2 when a status cannot be
# read. This is the endpoint behind transparencyreport.google.com. It needs no
# key but is undocumented, so any answer we don't recognise is a 2, never a
# pass. Google sometimes refuses a lookup as automated traffic, so an answer
# without a status is asked for again after a minute, twice at most.
# SAFE_BROWSING_STATUS_URL overrides the endpoint; the domain is appended.
set -euo pipefail

base=${SAFE_BROWSING_STATUS_URL:-https://transparencyreport.google.com/transparencyreport/api/v3/safebrowsing/status?site=}
(($#)) || set -- gregale.app gregale.dev
flagged=0
unknown=0
for domain in "$@"; do
  code=""
  for try in 1 2 3; do
    if ((try > 1)); then
      echo "safe browsing: $problem; asking again in 60 s" >&2
      sleep 60
    fi
    if ! body=$(curl -fsS --max-time 20 "$base$domain"); then
      problem="cannot read the status of $domain"
      continue
    fi
    # )]}' then [["sb.ssr",<status>,<5 booleans>,<updated ms>,"<domain>",<bool>]]
    row=$(tr -d '\n' <<<"$body" | grep -oE '\["sb\.ssr",[0-9]+,[^]]*\]' || true)
    if [[ "$row" == *"\"$domain\""* ]]; then
      code=$(cut -d, -f2 <<<"$row")
      problem="unrecognised status for $domain: $code"
      break
    fi
    problem="unrecognised answer for $domain: ${body:0:200}"
    if [[ "$body" == *google.com/sorry/* ]]; then
      problem="Google refused the lookup of $domain as automated traffic"
    fi
  done
  case "$code" in
    1) echo "safe browsing: $domain is not flagged" ;;
    6) echo "safe browsing: $domain is not flagged (Google has no data on it)" ;;
    2 | 3)
      echo "safe browsing: $domain is FLAGGED as unsafe (status $code)"
      flagged=1
      ;;
    *)
      echo "safe browsing: $problem" >&2
      unknown=1
      ;;
  esac
done
if ((flagged)); then
  echo "follow docs/runbooks/SafeBrowsingFlag.md"
  exit 1
fi
((unknown)) && exit 2
exit 0

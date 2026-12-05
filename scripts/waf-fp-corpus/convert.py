#!/usr/bin/env python3
"""Build JSONL request corpora for the WAF emergency library check.

TestEmergencyLibraryCorpus (pkg/edgewaf) reads the output through
FAAS_WAF_FP_CORPUS. Every line is one request:

  {"source": "csic", "id": "...", "label": "benign" | "attack:GM-0001" | "other",
   "method": "GET", "uri": "/path?q", "headers": {"Name": ["v"]}, "body": "..."}

"benign" requests must match no rule, "attack:GM-NNNN" ones should match that
rule, "other" ones (attacks of unrelated classes) are only reported.

  convert.py csic normalTrafficTraining.txt > csic.jsonl
  convert.py crs coreruleset/tests/regression/tests > crs.jsonl

See docs/ops/waf-emergency-rules.md for where to get both inputs.
"""

import base64
import json
import os
import re
import sys
from urllib.parse import urlsplit

# CRS rules whose positive tests are attacks a library rule targets.
CRS_ATTACK_RULES = {
    944150: "GM-0001",  # Log4j / Log4Shell
    944151: "GM-0001",
    944152: "GM-0001",
}

START = re.compile(r"^(GET|POST|PUT|DELETE|HEAD|OPTIONS|PATCH) (\S+) (HTTP/\d\.\d)$")


def path_of(target):
    if target.startswith("http://") or target.startswith("https://"):
        u = urlsplit(target)
        return (u.path or "/") + ("?" + u.query if u.query else "")
    return target


def emit(out, source, rid, label, method, uri, headers, body):
    out.write(json.dumps({
        "source": source, "id": rid, "label": label, "method": method,
        "uri": uri, "headers": headers, "body": body,
    }, ensure_ascii=False) + "\n")


def csic(path, out):
    """CSIC 2010 raw requests: start line, headers, blank line, then the body
    on the next line for POST/PUT, requests separated by blank lines."""
    with open(path, encoding="latin-1") as f:
        lines = [l.rstrip("\r\n") for l in f]
    i, n = 0, 0
    while i < len(lines):
        m = START.match(lines[i])
        if not m:
            i += 1
            continue
        method, target = m.group(1), m.group(2)
        headers, i = {}, i + 1
        while i < len(lines) and lines[i] != "":
            name, _, value = lines[i].partition(":")
            headers.setdefault(name.strip(), []).append(value.strip())
            i += 1
        body = ""
        if method in ("POST", "PUT"):
            while i < len(lines) and lines[i] == "":
                i += 1
            if i < len(lines) and not START.match(lines[i]):
                body = lines[i]
                i += 1
        n += 1
        emit(out, "csic", "csic-%d" % n, "benign", method, path_of(target), headers, body)


def parse_raw(raw):
    head, _, body = raw.replace("\r\n", "\n").partition("\n\n")
    first, *hlines = head.split("\n")
    parts = first.split(" ")
    if len(parts) < 2:
        return None
    headers = {}
    for l in hlines:
        name, _, value = l.partition(":")
        if name:
            headers.setdefault(name.strip(), []).append(value.strip())
    return parts[0], path_of(parts[1]), headers, body


def crs(root, out):
    import yaml  # only the CRS conversion needs PyYAML

    for dirpath, _, files in sorted(os.walk(root)):
        for name in sorted(files):
            if not name.endswith(".yaml"):
                continue
            with open(os.path.join(dirpath, name), encoding="utf-8") as f:
                doc = yaml.safe_load(f)
            if not isinstance(doc, dict):
                continue
            rule = doc.get("rule_id")
            for test in doc.get("tests") or []:
                for si, stage in enumerate(test.get("stages") or []):
                    inp, outp = stage.get("input") or {}, stage.get("output") or {}
                    log = outp.get("log") or {}
                    expect = log.get("expect_ids") or []
                    if expect:
                        label = "attack:" + CRS_ATTACK_RULES[rule] if rule in CRS_ATTACK_RULES else "other"
                    elif log.get("no_expect_ids"):
                        label = "benign"
                    else:
                        continue  # status-only stages say nothing about matching
                    rid = "crs-%s-%s-%d" % (rule, test.get("test_id"), si)
                    raw = inp.get("encoded_request")
                    if raw:
                        raw = base64.b64decode(raw).decode("utf-8", "replace")
                    raw = raw or inp.get("raw_request")
                    if raw:
                        parsed = parse_raw(raw)
                        if parsed is None:
                            continue
                        method, uri, headers, body = parsed
                    else:
                        method = inp.get("method", "GET")
                        uri = inp.get("uri", "/")
                        headers = {k: [str(v)] for k, v in (inp.get("headers") or {}).items()}
                        body = inp.get("data") or ""
                        if isinstance(body, list):
                            body = "\r\n".join(str(x) for x in body)
                    emit(out, "crs", rid, label, method, str(uri), headers, str(body))


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("csic", "crs"):
        sys.exit(__doc__)
    {"csic": csic, "crs": crs}[sys.argv[1]](sys.argv[2], sys.stdout)


if __name__ == "__main__":
    main()

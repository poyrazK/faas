#!/usr/bin/env python3
"""Write a JSONL corpus of benign modern requests (convert.py's format).

CSIC 2010 predates the traffic that worries the emergency library most:
code and config pasted into apps (AI chat, pastebins, CI and config editors)
and current framework wire formats. Each value below is ordinary text a user
sends; every one is placed in a query string, a form body and a JSON body.

  modern.py > modern.jsonl
"""

import json
import sys
from urllib.parse import quote

VALUES = {
    # Shell and Compose defaults nest ${...${...}}.
    "sh-default-nested": "PORT=${PORT:-${DEFAULT_PORT}}",
    "sh-array-index": 'echo "${arr[${i}]}"',
    "compose-image": "image: ${REGISTRY:-${DEFAULT_REGISTRY}}/web:${TAG:-latest}",
    "makefile": "OUT=${BUILD_DIR}/${${NAME}_VERSION}",
    # JavaScript and TypeScript template literals.
    "js-template-nested": "const label = `${user ? `${user.first} ${user.last}` : 'guest'}`;",
    "js-template-ternary": "return `${count} item${count === 1 ? '' : 's'}`;",
    "js-template-url": "fetch(`${API}/users/${id}?q=${encodeURIComponent(q)}`)",
    "ts-template-object": "log(`${JSON.stringify({ url: req.url })}`)",
    # Config placeholder syntaxes.
    "spring-default": "spring.datasource.url=${url:jdbc:postgresql://localhost/app}",
    "spring-nested": "app.base=${APP_BASE:${server.url}}",
    "grafana-format": 'rate(http_requests_total{job="${job:regex}"}[${__rate_interval}])',
    "grafana-url-var": "${url:raw}/dashboards",
    "github-actions": "run: echo ${{ secrets.TOKEN }} && echo ${{ github.sha }}",
    "terraform": 'name = "${var.prefix}-${var.env}"',
    "helm": "image: {{ .Values.image.repository }}:{{ .Chart.AppVersion }}",
    "kotlin": 'println("Hello ${user.name}, you have ${messages.size} messages")',
    "groovy-gstring": 'def s = "${a}${b}"',
    "dotenv": "DATABASE_URL=postgres://${PGUSER}:${PGPASSWORD}@${PGHOST}:5432/${PGDATABASE}",
    # Text that merely mentions the attacks.
    "security-blog": "Log4Shell used strings like jndi:ldap lookups; patch to 2.17.1.",
    "spring-docs": "Bind form fields to class properties with @ModelAttribute.",
    # Framework wire formats.
    "react-reply-formdata": '["$K1"]',
    "react-reply-promise": '"$@0"',
    "react-reply-path": '{"a":{"b":1},"c":"$0:a"}',
    "react-reply-date-map": '["$D2026-12-05T10:00:00.000Z","$Q1","$W2","$n12345"]',
    "react-constructor-word": '{"field":"constructorName","value":"$1:constructorName"}',
    "graphql": '{"query":"query($id: ID!) { user(id: $id) { name } }","variables":{"id":"42"}}',
    "mongo": '{"age":{"$gt":21},"$or":[{"a":1},{"b":2}]}',
    "money": "Total: $1,299.00 incl. $12:99 shipping",
    "jwt": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.c2lnbmF0dXJl",
}


def emit(rid, method, uri, headers, body):
    sys.stdout.write(json.dumps({"source": "modern", "id": rid, "label": "benign", "method": method,
                                 "uri": uri, "headers": headers, "body": body}) + "\n")


def main():
    ua = {"User-Agent": ["Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36"]}
    for name, v in VALUES.items():
        emit(name + "-query", "GET", "/search?q=" + quote(v, safe=""), ua, "")
        emit(name + "-form", "POST", "/paste", dict(ua, **{"Content-Type": ["application/x-www-form-urlencoded"]}),
             "title=snippet&content=" + quote(v, safe=""))
        emit(name + "-json", "POST", "/api/chat", dict(ua, **{"Content-Type": ["application/json"]}),
             json.dumps({"messages": [{"role": "user", "content": v}]}))


if __name__ == "__main__":
    main()

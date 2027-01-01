# Publish a sandbox session as a tool

An agent writes a script in a sandbox session, installs what it needs and gets
it working. Publishing turns that session into a **tool**: a versioned,
callable script with a JSON input and a JSON result, that agents find over MCP
and that you call from the CLI or the API (ADR-20261218142233). There is no
server to build or deploy, and nothing runs between calls.

Sandbox tools need the Hobby plan or higher, and are off until they are
switched on for your account.

## Write the script

A call runs one command in `/workspace`.

- **Input:** the call's JSON object arrives on stdin, and as
  `/workspace/.gregale/input.json`.
- **Result:** print one JSON object on stdout, or write it to
  `/workspace/.gregale/output.json`. Logs go to stderr.
- **Files:** anything left in `/workspace/.gregale/out/` comes back as one
  archive with a signed download link.
- **Failure:** exit with a non-zero code. The caller gets the code and the end
  of stderr.

```python
import json, sys

args = json.load(sys.stdin)
print("reading", args["ticker"], file=sys.stderr)
print(json.dumps({"ticker": args["ticker"], "summary": "..."}))
```

## Publish it

Describe the input as a JSON Schema whose root is an object, and give at least
one example input. Publishing runs every example, and the version becomes
ready only when all of them succeed.

```sh
gregale sandbox tool publish <session-id> \
  --name analyze-report \
  --entrypoint analyze.py \
  --description 'Summarize a financial report' \
  --schema input.json \
  --example acme=acme.json
```

- `--entrypoint` picks the interpreter from the extension: `.py`, `.js`,
  `.mjs`, `.ts` or `.sh`. For anything else pass `--command`.
- `--output-schema FILE` also checks every result.
- `--timeout 5m` sets how long one call may run (60 seconds by default). The
  more examples a version has, the shorter its longest timeout.
- Publishing under a name you already use makes the next version. A caller
  gets the newest ready one, or pins one with `analyze-report@2`.

**What a version keeps.** It keeps the session's disk: installed packages and
`/workspace`. It does not keep memory, running processes or environment
variables. **Every file on that disk ships with the tool, so delete keys and
tokens from it first.** A session with environment variables or brokered
credentials set cannot be published.

**The check for credentials.** Publishing looks for well-known keys (AWS,
Anthropic, GitHub, Google, OpenAI, live Stripe, Gregale deploy tokens) and
private keys in `/workspace` and the home directories. If it finds one, the
version fails with `secret_found` and the message names the file and line, never
the value. Delete the key and publish again. If it is not a secret, such as a
test fixture, add `gregale:allow-secret` to its line.

The check does not know every kind of secret: passwords and other providers'
keys pass. It also skips files of 1 MB or more, binary files and installed
packages such as `node_modules`.

## Call it

```sh
gregale sandbox tool call analyze-report --input-json '{"ticker":"ACME"}'
gregale sandbox tool call analyze-report@2 --input acme.json --key report-42
```

Each call starts a fresh session from the version, runs the command and closes
the session. Calls never see each other's files.

- **From the API:** `POST /v1/sandbox-tools/analyze-report/calls` with
  `{"input": {...}}` answers `202` with the call. Read
  `GET /v1/sandbox-tools/analyze-report/calls/{id}?wait=25` until it is
  `succeeded` or `failed`.
- **Retries:** send an `Idempotency-Key` (`--key`). A repeat answers with the
  first call instead of running it again.
- **From an agent:** start the Gregale MCP server with
  `--tools sandbox-tools`. Each tool you may call is listed under its own name
  with its description and input schema.

Results are kept for 7 days. `gregale sandbox tool history analyze-report`
lists the calls, who made them and how they ended.

## Share it

A tool is private until you grant it to another account or organization:

```sh
gregale sandbox tool grant analyze-report --to analyst@example.com --calls-per-day 100
gregale sandbox tool revoke analyze-report <grant-id>
```

They call it as `OWNER.analyze-report`; `gregale sandbox tool granted list`
shows them the name. A grant lasts 30 days unless you pass
`--expires-in-days`, and `--min-version` and `--max-version` limit it to some
versions.

**You pay for the sandbox time of the calls they make**, because they run in
your account. Two limits bound it: the calls per day on each grant, and a
spend cap on the tool.

### Cap what grantees may spend

```sh
gregale sandbox tool spend-cap set analyze-report 20
gregale sandbox tool get analyze-report
gregale sandbox tool spend-cap delete analyze-report
```

The cap is in US dollars a calendar month (UTC), over all of the tool's grants
together. A call past it is refused with `sandbox_tool_spend_cap_reached`
until the next month or until you raise it. Your own calls never count and are
never refused.

A call's cost is known only after it ends. Until then the cap holds the most
the call could cost: its memory for its whole timeout and one more minute. A
tool with a long timeout therefore reaches a small cap early, so set
`--timeout` close to what the tool needs. The cap counts use at the overage
rate; use covered by your plan can make the bill lower.

## Charge for it

Set a price per succeeded call. Failed calls and your own calls are free.

```sh
gregale sandbox tool price set analyze-report 0.05
gregale sandbox tool grant analyze-report --to acme --calls-per-day 100 --price 0.02
```

A price on a grant wins over the tool's. Gregale counts the charges and never
holds the money. After a month ends, close it and send each statement through
your own billing provider:

```sh
gregale sandbox tool statements --period 2026-11
gregale sandbox tool finalize --period 2026-11
gregale sandbox tool statement export <statement-id> --customer cus_123
```

### Stop calls from grantees who have not paid

```sh
gregale sandbox tool billing-policy set --block-overdue-after-days 14
gregale sandbox tool billing-policy get
gregale sandbox tool billing-policy delete
```

This is off by default. With it on, a grantee whose exported invoice is still
unpaid that many days after its due date is refused
(`sandbox_tool_invoice_overdue`) on all of your tools, free ones too. `get`
lists who is refused. Once the invoice is paid, calls usually work again
within 15 minutes of the grantee's next try. Gregale refuses nobody when it
has not been able to read the payment status for a day.

## Limits

| | Hobby | Pro | Scale |
|---|---|---|---|
| Tools | 5 | 50 | 200 |
| Versions per tool | 5 | 20 | 50 |
| Calls queued or running | 5 | 20 | 100 |
| of those, from grantees | 4 | 15 | 80 |
| Grants per tool | 10 | 50 | 200 |

An input is at most 256 KiB, a result 1 MiB, a schema 64 KiB, and a version
has at most 5 examples. Each version's stored disk is billed as checkpoint
storage. Delete versions you no longer need with
`gregale sandbox tool delete analyze-report@1`; without `@1` it deletes the
tool, all its versions and its grants. An agent deletes with
`gregale_delete_sandbox_tool`, giving `version` or `all_versions`: the first
call deletes nothing. It says which versions, grantees and active calls the
delete would affect, and returns the `confirm` value the delete needs. If
versions or grants change before then, the delete is refused. A call whose
command has started finishes; every other active call fails, and so do later
ones.

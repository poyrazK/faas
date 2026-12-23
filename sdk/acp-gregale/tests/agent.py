"""An ACP agent for the tests, spoken to over stdio. A prompt's text picks what it does."""

import json
import os
import sys
import time


def send(**message):
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", **message}, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def say(text):
    send(method="session/update", params={"sessionId": "s1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": text}}})


def ask(method, **params):
    send(id="agent-1", method=method, params={"sessionId": "s1", **params})
    return json.loads(sys.stdin.readline())


sys.stdin.reconfigure(encoding="utf-8")
sys.stdout.reconfigure(encoding="utf-8")
if os.environ.get("NOISE"):
    print("welcome to the shell", flush=True)
capabilities = None
while line := sys.stdin.readline():
    m = json.loads(line)
    method = m.get("method")
    if method == "initialize":
        capabilities = m["params"]["clientCapabilities"]
        send(id=m["id"], result={"protocolVersion": m["params"]["protocolVersion"], "agentCapabilities": {}, "authMethods": []})
    elif method == "session/new":
        send(id=m["id"], result={"sessionId": "s1"})
    elif method == "session/prompt":
        text = m["params"]["prompt"][0]["text"]
        if text == "capabilities":
            say(json.dumps(capabilities))
        elif text == "read my disk":
            say(f"refused {ask('fs/read_text_file', path='/etc/passwd')['error']['code']}")
        elif text == "permission":
            tool = {"toolCallId": "t1", "title": "rm", "kind": "delete", "status": "pending"}
            say(json.dumps(ask("session/request_permission", toolCall=tool, options=[{"optionId": "yes", "name": "Allow", "kind": "allow_once"}])["result"]["outcome"]["optionId"]))
        elif text == "crash":
            sys.stderr.write("no API key set\n")
            sys.exit(3)
        else:
            if text == "log":
                print("a log line", file=sys.stderr, flush=True)
            say(f"echo {len(text)} {text[:40]}")
        send(id=m["id"], result={"stopReason": "end_turn"})
if os.environ.get("IGNORE_EOF"):
    time.sleep(60)

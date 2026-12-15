#!/usr/bin/env python3
"""gregale_desktop as an MCP stdio server, over a desktop bridge.

The bridge is TestMetalAgentDesktopTool's (pkg/e2etest/agentchain) with
FAAS_E2E_DESKTOP_BRIDGE set: each tools/call runs one real gregale_desktop
call through apid, agentd, schedd and vmmd, and answers the tool result's
text and its screenshot. The tool's name, description and schema are the
bridge's toolset manifest's, so the agent sees what a stateless agent sees.

  python3 scripts/agent-eval/desktop_bridge_mcp.py --bridge http://127.0.0.1:18790
"""

import argparse
import json
import sys
import urllib.error
import urllib.request

TOOL = "gregale_desktop"


def http(bridge: str, method: str, path: str, body: dict | None = None, timeout: float = 420) -> dict:
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(bridge + path, data=data, method=method, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as res:
            return json.loads(res.read())
    except urllib.error.HTTPError as e:
        try:
            body = json.loads(e.read() or b"{}")
        except ValueError:
            body = {}
        return (body if isinstance(body, dict) else {}) | {"error": f"bridge HTTP {e.code}"}
    except (OSError, ValueError) as e:
        # A bridge that restarted, a call past the timeout or an answer that
        # is not JSON is one failed tool call, not the end of the server.
        return {"error": f"bridge: {e}"}


def tool_definition(bridge: str) -> dict:
    manifest = http(bridge, "GET", "/tool", timeout=30)
    for tool in manifest.get("tools", []):
        if tool["name"] == TOOL:
            return {"name": TOOL, "description": tool["description"], "inputSchema": tool["inputSchema"]}
    raise SystemExit(f"the bridge's toolset has no {TOOL}: {manifest}")


def call(bridge: str, arguments: dict) -> dict:
    out = http(bridge, "POST", "/call", arguments)
    if out.get("error") and not out.get("text"):
        return {"content": [{"type": "text", "text": f"{TOOL}: {out['error']}"}], "isError": True}
    content = [{"type": "text", "text": out.get("text", "")}]
    if out.get("image_base64"):
        content.append({"type": "image", "data": out["image_base64"], "mimeType": "image/jpeg"})
    return {"content": content}


def serve(bridge: str) -> None:
    tool = tool_definition(bridge)
    for line in sys.stdin:
        if not line.strip():
            continue
        msg = json.loads(line)
        method, mid = msg.get("method"), msg.get("id")
        if mid is None:
            continue  # notifications
        if method == "initialize":
            result = {"protocolVersion": msg.get("params", {}).get("protocolVersion", "2025-06-18"),
                      "capabilities": {"tools": {}}, "serverInfo": {"name": "gregale-desktop-bridge", "version": "1"}}
        elif method == "tools/list":
            result = {"tools": [tool]}
        elif method == "tools/call":
            params = msg.get("params", {})
            if params.get("name") != TOOL:
                result = {"content": [{"type": "text", "text": f"unknown tool {params.get('name')}"}], "isError": True}
            else:
                result = call(bridge, params.get("arguments") or {})
        elif method == "ping":
            result = {}
        else:
            sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": f"no method {method}"}}) + "\n")
            sys.stdout.flush()
            continue
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": result}) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--bridge", default="http://127.0.0.1:18790")
    serve(parser.parse_args().bridge.rstrip("/"))

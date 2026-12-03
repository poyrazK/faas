"""The live view ports' smoke check, run inside the desktop container by
smoke.sh (ADR-20261124075005 §5 and amendment 8): both ports serve the page
and noVNC's client module and upgrade to the VNC socket; the input port takes
a dropped file into ~/Desktop, lists it and gives it back; the view-only
port takes none.
"""

import json
import os
import socket
import sys
import urllib.error
import urllib.request

INPUT, VIEW_ONLY = 6080, 6081
OK = {"X-Desktop-View": "1"}


def call(port, path, body=None, headers=None):
    req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", data=body, headers=headers or {},
                                 method="POST" if body is not None else "GET")
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        with e:
            return e.code, e.read()


def upgrades(port):
    """A WebSocket upgrade gets 101 and then the VNC server's banner."""
    with socket.create_connection(("127.0.0.1", port), timeout=10) as s:
        s.sendall(b"GET /websockify HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\n"
                  b"Connection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
                  b"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: binary\r\n\r\n")
        data = b""
        while b"RFB 003." not in data:
            chunk = s.recv(4096)
            if not chunk:
                break
            data += chunk
        return data.startswith(b"HTTP/1.1 101") and b"RFB 003." in data


def check(ok, what):
    if not ok:
        print(f"view: {what}", file=sys.stderr)
        sys.exit(1)


def main():
    for port, input_ in ((INPUT, True), (VIEW_ONLY, False)):
        status, page = call(port, "/")
        check(status == 200 and b'from "./core/rfb.js"' in page, f"port {port} does not serve the live view page")
        check(call(port, "/core/rfb.js")[0] == 200, f"port {port} does not serve noVNC's client module")
        check(upgrades(port), f"port {port} does not bridge to VNC")
        caps = json.loads(call(port, "/gregale/caps")[1])
        check(caps["input"] is input_ and caps["files"] is input_, f"port {port} caps {caps}")

    status, body = call(INPUT, "/gregale/upload?name=dropped.txt", b"dropped by smoke", OK)
    check(status == 201, f"upload: {status} {body!r}")
    path = os.path.join(os.environ["HOME"], "Desktop", "dropped.txt")
    with open(path, "rb") as f:
        check(f.read() == b"dropped by smoke", "the dropped file's content")
    names = [f["name"] for f in json.loads(call(INPUT, "/gregale/files", headers=OK)[1])["files"]]
    check("dropped.txt" in names, f"files lists {names}")
    check(call(INPUT, "/gregale/files/dropped.txt", headers=OK) == (200, b"dropped by smoke"), "download")
    check(call(INPUT, "/gregale/upload?name=x.txt", b"x")[0] == 403, "an upload without the header was taken")
    check(call(VIEW_ONLY, "/gregale/upload?name=x.txt", b"x", OK)[0] == 403, "the view-only port took a file")
    print("view: pages, VNC bridges, drop, list and download ok")


if __name__ == "__main__":
    main()

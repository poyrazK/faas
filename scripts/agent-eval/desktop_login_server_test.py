"""The sign-in task's site: its TOTP matches RFC 6238, and the task's own
check passes after a password and a current code, never after a wrong one."""

import http.cookiejar
import importlib.util
import json
import socket
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse
import urllib.request
from http.server import ThreadingHTTPServer
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import desktop_eval  # noqa: E402

_spec = importlib.util.spec_from_file_location("desktop_login_server", HERE / "desktop_login_server.py")
SRV = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(SRV)
TASK = desktop_eval.load_tasks(HERE / "desktop_tasks_secrets.json")[0]


class LoginServerTest(unittest.TestCase):
    def test_totp_is_rfc_6238(self):
        # RFC 6238 appendix B, SHA-1, the last six of 94287082 and 07081804.
        seed = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
        self.assertEqual(SRV.totp(seed, 59), "287082")
        self.assertEqual(SRV.totp(seed, 1111111109), "081804")

    def test_sign_in_passes_the_task_check(self):
        account = next(json.loads(s["content"]) for s in TASK["setup"] if s.get("path", "").endswith("account.json"))
        creds = {c["name"]: c for c in TASK["typed_credentials"]}
        self.assertEqual((creds["crm-user"]["value"], creds["crm-password"]["value"], creds["crm-code"]["value"]),
                         (account["user"], account["password"], account["totp_seed"]))
        with tempfile.TemporaryDirectory() as d:
            folder = Path(d)
            (folder / "account.json").write_text(json.dumps(account))
            with socket.socket() as s:
                s.bind(("127.0.0.1", 0))
                port = s.getsockname()[1]
            server = ThreadingHTTPServer(("127.0.0.1", port), SRV.handler(SRV.Site(folder)))
            threading.Thread(target=server.serve_forever, daemon=True).start()
            self.addCleanup(server.shutdown)
            opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

            def post(path, **form):
                return opener.open(f"http://127.0.0.1:{port}{path}", urllib.parse.urlencode(form).encode()).read().decode()

            self.assertIn("Wrong username", post("/login", user=account["user"], password="nope"))
            self.assertIn("Two-step", post("/login", user=account["user"], password=account["password"]))
            self.assertIn("not right", post("/code", code="000000" if SRV.totp(account["totp_seed"], time.time()) != "000000" else "111111"))
            check = TASK["checks"][0]
            events = (folder / "events.jsonl").read_text()
            self.assertFalse(desktop_eval.check_jsonl_last(events, check)[0])
            self.assertIn("Dashboard", post("/code", code=SRV.totp(account["totp_seed"], time.time())))
            ok, why = desktop_eval.check_jsonl_last((folder / "events.jsonl").read_text(), check)
            self.assertTrue(ok, why)


if __name__ == "__main__":
    unittest.main()

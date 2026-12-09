"""The harder and the text desktop tasks' web apps: each one's happy path, driven over HTTP,
passes the task's own check, and the traps (the validation error, the failed
first save, the login) are there."""

import http.cookiejar
import json
import socket
import subprocess
import sys
import tempfile
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import desktop_eval  # noqa: E402

TASKS = {t["id"]: t for f in ("desktop_tasks_hard.json", "desktop_tasks_text.json")
         for t in desktop_eval.load_tasks(HERE / f)}


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class App:
    def __init__(self, name):
        self.dir = tempfile.mkdtemp()
        self.port = free_port()
        self.proc = subprocess.Popen([sys.executable, str(HERE / "desktop_apps_server.py"), name, str(self.port), self.dir])
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        for _ in range(100):
            try:
                socket.create_connection(("127.0.0.1", self.port), timeout=0.2).close()
                break
            except OSError:
                time.sleep(0.05)

    def close(self):
        self.proc.terminate()
        self.proc.wait()

    def get(self, path):
        with self.opener.open(f"http://127.0.0.1:{self.port}{path}") as r:
            return r.status, r.read().decode()

    def post(self, path, fields=None, body=None):
        data = json.dumps(body).encode() if body is not None else urllib.parse.urlencode(fields).encode()
        req = urllib.request.Request(f"http://127.0.0.1:{self.port}{path}", data=data,
                                     headers={"Content-Type": "application/json"} if body is not None else {})
        try:
            with self.opener.open(req) as r:
                return r.status, r.read().decode()
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode()

    def check(self, task_id):
        check = TASKS[task_id]["checks"][0]
        path = Path(self.dir) / "submissions.jsonl"
        return desktop_eval.check_jsonl_last(path.read_text() if path.exists() else None, check)


class Apps(unittest.TestCase):
    def app(self, name):
        a = App(name)
        self.addCleanup(a.close)
        return a

    def test_report_downloads_the_csv(self):
        a = self.app("report")
        self.assertIn("/sales.csv", a.get("/")[1])
        lines = a.get("/sales.csv")[1].splitlines()
        want = TASKS["report-clean"]["checks"][0]["lines"]
        self.assertEqual([line for line in lines if not line.startswith("test,")], want)

    def test_relay(self):
        a = self.app("relay")
        a.post("/", {"code": "GX-4471-QZ", "priority": "high"})
        self.assertEqual(a.check("ticket-relay")[0], True)

    def test_kanban_save(self):
        a = self.app("kanban")
        self.assertIn("draggable", a.get("/")[1])
        a.post("/save", body={"todo": ["Update pricing page"], "doing": ["Migrate billing"],
                              "done": ["Write release notes", "Fix login bug"]})
        self.assertEqual(a.check("kanban-drag")[0], True)

    def test_export_modal(self):
        a = self.app("export")
        self.assertIn("class=modal", a.get("/export")[1])
        a.post("/export", {"format": "json", "archived": "yes"})
        self.assertEqual(a.check("hover-export")[0], True)

    def test_invoices_need_login_and_save_the_due_date(self):
        a = self.app("invoices")
        self.assertIn("Sign in", a.get("/invoices")[1])
        self.assertIn("Wrong user", a.post("/login", {"user": "finance", "password": "nope"})[1])
        a.post("/login", {"user": "finance", "password": "ledger-42"})
        listing = a.get("/invoices?status=overdue")[1]
        self.assertIn("/invoice/1042", listing)
        self.assertNotIn("/invoice/1044", listing)
        self.assertIn("type=date", a.get("/invoice/1042")[1])
        a.post("/invoice/1042", {"due": "2027-01-15", "note": "Extended per call"})
        self.assertEqual(a.check("invoice-due-date")[0], True)

    def test_wizard_refuses_a_bare_phone_then_finishes(self):
        a = self.app("wizard")
        a.post("/", {"step": "1", "company": "Acme Robotics", "size": "11-50"})
        refused = a.post("/", {"step": "2", "company": "Acme Robotics", "size": "11-50", "email": "ops@acme.test",
                               "phone": "555-0100"})[1]
        self.assertIn("must look like", refused)
        confirm = a.post("/", {"step": "2", "company": "Acme Robotics", "size": "11-50", "email": "ops@acme.test",
                               "phone": "+1-555-0100"})[1]
        self.assertIn("Step 3", confirm)
        a.post("/", {"step": "3", "company": "Acme Robotics", "size": "11-50", "email": "ops@acme.test",
                     "phone": "+1-555-0100", "agree": "yes"})
        self.assertEqual(a.check("wizard-validation")[0], True)

    def test_notes_fail_the_first_save(self):
        a = self.app("notes")
        code, _ = a.post("/", {"title": "Q4 plan", "body": "Ship the desktop eval."})
        self.assertEqual(code, 503)
        self.assertFalse(a.check("flaky-save")[0])
        a.post("/", {"title": "Q4 plan", "body": "Ship the desktop eval."})
        self.assertEqual(a.check("flaky-save")[0], True)

    def test_tiles_record_the_picked_label(self):
        a = self.app("tiles")
        _, body = a.get("/")
        self.assertIn("<canvas", body)
        self.assertNotIn(">Orion-71<", body)  # drawn, not in the page's text
        a.post("/", body={"tile": "Orion-71"})
        self.assertEqual(a.check("canvas-tile")[0], True)
        # A wrong pick, before or after, fails it.
        a.post("/", body={"tile": "Orion-1"})
        a.post("/", body={"tile": "Orion-71"})
        self.assertFalse(a.check("canvas-tile")[0])

    def test_roster_approves_by_request(self):
        a = self.app("roster")
        _, body = a.get("/")
        self.assertEqual(body.count("<button>Approve</button>"), 300)
        a.post("/", {"id": "AR-1213"})
        self.assertEqual(a.check("roster-approve")[0], True)
        # Approving the decoy as well fails it.
        a.post("/", {"id": "AR-1037"})
        a.post("/", {"id": "AR-1213"})
        self.assertFalse(a.check("roster-approve")[0])

    def test_prefs_count_other_changes(self):
        a = self.app("prefs")
        _, body = a.get("/")
        self.assertIn("name=digest checked", body)
        kept = {f"p{i}": "on" for i in range(60) if i % 3 == 0 and i not in (44, 51)}
        a.post("/", {**kept, "signin": "on"})
        self.assertEqual(a.check("prefs-long")[0], True)
        a.post("/", {**kept, "signin": "on", "p1": "on"})
        self.assertFalse(a.check("prefs-long")[0])


if __name__ == "__main__":
    unittest.main()

"""The harder and the text desktop tasks' web apps: each one's happy path, driven over HTTP,
passes the task's own check, and the traps (the validation error, the failed
first save, the login) are there."""

import http.cookiejar
import importlib.util
import json
import re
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

_spec = importlib.util.spec_from_file_location("desktop_apps_server", HERE / "desktop_apps_server.py")
SRV = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(SRV)
TASKS = {t["id"]: t for f in ("desktop_tasks_hard.json", "desktop_tasks_text.json", "desktop_tasks_long.json",
                                                "desktop_tasks_cross.json")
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

    def multipart(self, path, fields, file):
        boundary = "gregaleboundary"
        parts = [f"--{boundary}\r\nContent-Disposition: form-data; name=\"{k}\"\r\n\r\n{v}\r\n".encode() for k, v in fields.items()]
        name, filename, content = file
        parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"{name}\"; filename=\"{filename}\"\r\n"
                     "Content-Type: application/pdf\r\n\r\n".encode() + content + b"\r\n")
        data = b"".join(parts) + f"--{boundary}--\r\n".encode()
        req = urllib.request.Request(f"http://127.0.0.1:{self.port}{path}", data=data,
                                     headers={"Content-Type": f"multipart/form-data; boundary={boundary}"})
        with self.opener.open(req) as r:
            return r.status, r.read().decode()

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

    # --- the long tasks (desktop_tasks_long.json) ---

    def setup_content(self, task_id, path):
        return next(s["content"] for s in TASKS[task_id]["setup"] if s.get("path") == path)

    def test_upload_records_the_file_it_was_sent(self):
        a = self.app("upload")
        self.assertIn("type=file", a.get("/")[1])
        r = "/home/app/Documents/receipts/2026"
        for path, want in ((f"{r}/10/receipt-1123.pdf", False), (f"{r}/11/receipt-1123.pdf", True)):
            a.multipart("/", {"amount": "84.50", "category": "travel"},
                        ("receipt", "receipt-1123.pdf", self.setup_content("upload-receipt", path).encode()))
            self.assertEqual(a.check("upload-receipt")[0], want, path)

    def test_dropzone_has_no_picker_and_takes_the_signed_contract(self):
        a = self.app("dropzone")
        body = a.get("/")[1]
        self.assertNotIn("type=file", body)
        self.assertIn("addEventListener('drop'", body)
        c = "/home/app/Documents/contracts"
        a.multipart("/", {}, ("doc", "msa-harborline-signed.pdf", self.setup_content("drop-upload", f"{c}/msa-harborline-signed.pdf").encode()))
        self.assertTrue(a.check("drop-upload")[0])
        a.multipart("/", {}, ("doc", "msa-harborline-draft.pdf", self.setup_content("drop-upload", f"{c}/msa-harborline-draft.pdf").encode()))
        self.assertFalse(a.check("drop-upload")[0])

    def test_issue_token_prints_the_code_the_check_wants(self):
        script = self.setup_content("terminal-token", "/home/app/bin/issue-token")
        out = subprocess.run([sys.executable, "-c", script], capture_output=True, text=True, check=True).stdout
        code = TASKS["terminal-token"]["checks"][0]["fields"]["code"]
        self.assertEqual(out.strip(), "Device activation code: " + code)
        self.assertNotIn(code, script)
        a = self.app("activate")
        a.post("/", {"code": " " + code + " "})
        self.assertTrue(a.check("terminal-token")[0])

    def test_callback_wants_the_exact_name_row(self):
        rows = self.setup_content("csv-callback", "/home/app/Documents/contacts.csv").splitlines()[1:]
        names = [r.split(",")[0] for r in rows]
        self.assertIn("Dana Whitfield-Ross", names)
        a = self.app("callback")
        name, phone, email = next(r.split(",") for r in rows if r.startswith("Dana Whitfield,"))
        a.post("/", {"name": name, "phone": phone, "email": email})
        self.assertTrue(a.check("csv-callback")[0])

    def test_runbook_draws_the_command_only_on_a_canvas(self):
        a = self.app("runbook")
        body = a.get("/")[1]
        self.assertIn("<canvas", body)
        self.assertNotIn("ready-4512", body)
        self.assertNotIn("k7q2", body)
        codes = json.loads(re.search(r"fromCharCode\(\.\.\.(\[[0-9, ]*\])", body).group(1))
        key = int(re.search(r"n\^(\d+)", body).group(1))
        self.assertEqual("".join(chr(n ^ key) for n in reversed(codes)), SRV.RUNBOOK_COMMAND)
        self.assertIn("echo ready-4512 > ~/proj/k7q2/ok", SRV.RUNBOOK_COMMAND)
        self.assertEqual(TASKS["canvas-command"]["checks"][0]["lines"], ["ready-4512"])

    def test_limits_download_edit_upload(self):
        a = self.app("limits")
        conf = a.get("/limits.conf")[1]
        self.assertIn("burst = 20", conf)
        a.multipart("/", {}, ("conf", "limits.conf", conf.encode()))
        self.assertFalse(a.check("download-edit-upload")[0])
        a.multipart("/", {}, ("conf", "limits.conf", conf.replace("burst = 20", "burst = 50").encode()))
        self.assertTrue(a.check("download-edit-upload")[0])
        a.multipart("/", {}, ("conf", "limits.conf", (conf.replace("burst = 20", "burst = 50") + "\n\n").encode()))
        self.assertTrue(a.check("download-edit-upload")[0], "an editor's trailing newlines are fine")
        edited = conf.replace("burst = 20", "burst = 50")
        for wrong in (edited.replace("120", "12"), edited + "debug = true\n", edited.replace("# Acme rate limits\n", ""),
                      edited + "filename = limits.conf\n", edited + "burst = 50\n"):
            a.multipart("/", {}, ("conf", "limits.conf", wrong.encode()))
            self.assertFalse(a.check("download-edit-upload")[0], wrong)

    def test_cross_task_data_comes_from_the_server(self):
        self.assertEqual(self.setup_content("terminal-token", "/home/app/bin/issue-token"), SRV.ISSUE_TOKEN)
        self.assertEqual(TASKS["terminal-token"]["checks"][0]["fields"]["code"], SRV.TOKEN)
        self.assertEqual(self.setup_content("csv-callback", "/home/app/Documents/contacts.csv"), SRV.contacts_csv())
        want = next(c for c in SRV.CONTACTS if c[0] == "Dana Whitfield")
        self.assertEqual(TASKS["csv-callback"]["checks"][0]["fields"], dict(zip(("name", "phone", "email"), want)))

    def test_key_is_shown_only_by_the_page_script(self):
        a = self.app("key")
        body = a.get("/")[1]
        key = TASKS["key-copy"]["checks"][0]["lines"][0]
        self.assertEqual(body.count(key), 1)
        self.assertIn("const K=", body)

    def test_grid_saves_only_the_changed_rows(self):
        a = self.app("grid")
        body = a.get("/")[1]
        self.assertIn("SKU-1487", body)  # in the script's data, not a row: the grid draws only rows in view
        self.assertNotIn(">SKU-1487<", body)
        a.post("/", body={"changes": {"SKU-1487": {"qty": "12", "price": "19.95"}}})
        self.assertEqual(a.check("grid-edit")[0], True)
        a.post("/", body={"changes": {"SKU-1487": {"qty": "12", "price": "19.95"}, "SKU-1478": {"qty": "12", "price": "1.00"}}})
        self.assertFalse(a.check("grid-edit")[0])

    def test_mixer_regions_booking(self):
        for name, task, good, bad in (
                ("mixer", "mixer-levels", {"volume": 37, "bass": -4, "treble": 6}, {"volume": 38, "bass": -4, "treble": 6}),
                ("regions", "regions-multi", {"regions": ["us-east-2", "eu-west-3", "ap-southeast-4", "sa-east-1"]},
                 {"regions": ["us-east-1", "us-east-2", "eu-west-3", "ap-southeast-4", "sa-east-1"]}),
                ("booking", "booking-calendar", {"checkin": "2027-03-28", "checkout": "2027-04-03", "guests": 3, "room": "Deluxe twin"},
                 {"checkin": "2027-03-28", "checkout": "2027-04-03", "guests": 3, "room": "Deluxe king"})):
            a = self.app(name)
            a.post("/", body=good)
            self.assertEqual(a.check(task)[0], True, name)
            a.post("/", body=bad)
            self.assertFalse(a.check(task)[0], name)

    def test_bank_has_one_transaction_the_ledger_lacks(self):
        a = self.app("bank")
        rows = []
        for n in (1, 2, 3):
            body = a.get(f"/?page={n}")[1]
            rows += re.findall(r"<tr><td>([0-9-]+)</td><td>([^<]+)</td><td[^>]*>([0-9.]+)</td>", body)
        self.assertEqual(len(rows), 30)
        ledger = set()
        for month in ("10", "11"):
            text = self.setup_content("bank-reconcile", f"/home/app/ledger/2026-{month}.csv")
            ledger |= {tuple(line.split(",")) for line in text.splitlines()[1:]}
        missing = [r for r in rows if r not in ledger]
        self.assertEqual(missing, [("2026-11-09", "Cloudline Hosting", "95.68")])
        a.post("/", {"id": "BK-5119"})
        self.assertEqual(a.check("bank-reconcile")[0], True)
        a.post("/", {"id": "BK-5116"})
        self.assertFalse(a.check("bank-reconcile")[0])

    def test_config_check_reports_one_problem_at_a_time(self):
        spec = importlib.util.spec_from_file_location("check", HERE / "desktop_config_check.py")
        check = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(check)
        text = self.setup_content("config-fix", "/home/app/app/config.ini")
        for broken, fixed, says in (("timout =", "timeout =", "did you mean 'timeout'"),
                                    ("port = 80800", "port = 8080", "listens on 8080"),
                                    ("pool = 10\n", "pool = 10\nsslmode = require\n", "sslmode = require"),
                                    ("level = verbose", "level = debug", "now called 'debug'")):
            self.assertIn(says, check.problem(text))
            text = text.replace(broken, fixed)
        self.assertIsNone(check.problem(text))
        ok, why = desktop_eval.check_file(text, TASKS["config-fix"]["checks"][0])
        self.assertTrue(ok, why)


if __name__ == "__main__":
    unittest.main()

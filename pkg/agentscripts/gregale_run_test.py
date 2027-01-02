"""Runs scripts as agentd does, against stand-ins for the gateway and a model."""

import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

HELPER = os.path.join(os.path.dirname(os.path.abspath(__file__)), "gregale_run.py")
MARK = "gregale-script-stopped: "


class Server(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.seen.append((self.path, body))
        status, answer = self.server.answers.pop(0)
        if answer is None:  # the answer is lost
            self.connection.close()
            return
        data = json.dumps(answer).encode()
        self.send_response(status)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


def called(text, error=False):
    return 200, {"jsonrpc": "2.0", "id": 1, "result": {"content": [{"type": "text", "text": text}], "isError": error}}


def said(text):
    return 200, {"content": [{"type": "text", "text": text}]}


class ScriptTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.server = HTTPServer(("127.0.0.1", 0), Server)
        self.server.answers, self.server.seen = [], []
        self.server.handle_error = lambda *a: None
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)

    def run_script(self, body, answers=(), inputs=None, **env):
        self.server.answers[:] = list(answers)
        where = self.dir.name
        script, out = os.path.join(where, "script.py"), os.path.join(where, "out")
        with open(script, "w") as f:
            f.write("from gregale_run import *\n" + body)
        with open(os.path.join(where, "event.json"), "w") as f:
            json.dump(inputs or {}, f)
        url = "http://127.0.0.1:%d" % self.server.server_port
        done = subprocess.run(
            [sys.executable, "-B", HELPER, script],
            capture_output=True,
            text=True,
            timeout=30,
            env={
                "PATH": os.environ["PATH"],
                "GREGALE_SCRIPT_INPUT_DIR": where,
                "GREGALE_SCRIPT_OUTPUT_DIR": out,
                "GREGALE_CAPABILITY_MCP_URL": url + "/mcp",
                "HTTP_PROXY": "http://127.0.0.1:9",
                **{k: v.replace("URL", url) for k, v in env.items()},
            },
        )
        result = os.path.join(out, "result.json")
        value = None
        if os.path.exists(result):
            with open(result) as f:
                value = json.load(f)
        last = done.stderr.rstrip("\n").rsplit("\n", 1)[-1]
        stopped = json.loads(last[len(MARK) :]) if last.startswith(MARK) else None
        return done, value, stopped

    def assertStopped(self, run, step, reason):
        done, _, stopped = run
        self.assertEqual(done.returncode, 1, done.stderr)
        self.assertIsNotNone(stopped, done.stderr)
        self.assertEqual(stopped["step"], step)
        self.assertIn(reason, stopped["reason"])

    def test_follows_its_steps(self):
        done, value, stopped = self.run_script(
            'o = tool("read", "shop__get", {"id": inputs["order"]})\n'
            'n = sh("count", "printf 3").strip()\n'
            'expect(o["total"] > 0, "no total")\n'
            'finish({"total": o["total"], "n": n})\n',
            [called('{"total": 7}')],
            {"order": 12},
        )
        self.assertEqual((done.returncode, value, stopped), (0, {"total": 7, "n": "3"}, None), done.stderr)
        self.assertEqual(self.server.seen[0][1]["params"], {"name": "shop__get", "arguments": {"id": 12}})

    def test_says_where_it_stopped(self):
        cases = [
            ('tool("pay", "x", {})', [called("not allowed", True)], "pay", "x failed: not allowed"),
            ('tool("pay", "x", {})', [(200, {"error": {"message": "unknown tool"}})], "pay", "unknown tool"),
            ('tool("pay", "x", {})', [(403, {"code": "no"})], "pay", "HTTP 403"),
            ('tool("pay", "x", {})', [(0, None)], "pay", "may have happened"),
            ('sh("build", "echo bad >&2; exit 4")', [], "build", "ended with 4: bad"),
            ('sh("a", "true"); expect(False, "the page changed")', [], "a", "the page changed"),
            ('sh("a", "true"); sh("a", "true")', [], "a", "used twice"),
            ('sh("a", "true"); inputs["missing"]', [], "a", "KeyError"),
            ('sh("a", "true")', [], "a", "without finish()"),
            ('import sys; sys.exit("bye")', [], "", "exited with bye"),
            ("finish([1])", [], "", "must be a JSON object"),
        ]
        for body, answers, step, reason in cases:
            with self.subTest(body):
                self.assertStopped(self.run_script(body, answers), step, reason)

    def test_the_stop_line_comes_last(self):
        cases = [
            ('print("hello"); sh("a", "true"); stop("changed")', "a", "changed"),
            ('sh("a", "head -c 9000000 /dev/zero | tr \\\\0 x >&2"); stop("changed")', "a", "changed"),
            ('import os; print("x" * 9000000); sh("a", "true"); stop("changed")', "a", "changed"),
            ('import os; sh("a", "true"); os.kill(os.getpid(), 9)', "", "signal 9"),
            ('import os; os._exit(3)', "", "exited with 3"),
        ]
        for body, step, reason in cases:
            with self.subTest(body):
                run = self.run_script(body)
                self.assertStopped(run, step, reason)
                self.assertLess(len(run[0].stdout) + len(run[0].stderr), 8 << 20)

    def test_a_call_can_outlast_the_first_deadline(self):
        # An approval moves the run's deadline, which the script cannot see.
        done, value, _ = self.run_script('finish({"v": tool("pay", "x", {})})', [called("1")], GREGALE_RUN_DEADLINE="1")
        self.assertEqual(value, {"v": 1}, done.stderr)

    def test_a_cut_answer_says_so(self):
        cut = (200, {"choices": [{"finish_reason": "length", "message": {"content": ""}}]})
        for answer, env in ((cut, "OPENAI_BASE_URL"), ((200, {"stop_reason": "max_tokens", "content": []}), "ANTHROPIC_BASE_URL")):
            with self.subTest(env):
                self.server.seen.clear()
                run = self.run_script('ask("label", "?", {}, model="m", max_tokens=9)', [answer], **{env: "URL"})
                self.assertStopped(run, "label", "cut at 9 tokens")
                self.assertEqual(len(self.server.seen), 1)

    def test_a_lost_answer_is_not_sent_again(self):
        self.run_script('tool("pay", "x", {})', [(0, None), called("again")])
        self.assertEqual(len(self.server.seen), 1)

    def test_asks_the_model(self):
        schema = '{"type": "object", "required": ["label"], "properties": {"label": {"enum": ["bug", "idea"]}}}'
        body = 'finish(ask("label", "Which?", %s, model="m"))' % schema
        for env, path in (("ANTHROPIC_BASE_URL", "URL/i/1"), ("ANTHROPIC_BASE_URL", "URL/i/1/v1")):
            with self.subTest(path):
                self.server.seen.clear()
                done, value, _ = self.run_script(body, [said('{"label": "other"}'), said('Sure: {"label": "bug"}')], **{env: path})
                self.assertEqual(value, {"label": "bug"}, done.stderr)
                self.assertEqual([p for p, _ in self.server.seen], ["/i/1/v1/messages"] * 2)
        openai = (200, {"choices": [{"message": {"content": '{"label": "idea"}'}}]})
        self.server.seen.clear()
        _, value, _ = self.run_script(body, [openai], OPENAI_BASE_URL="URL/i/2/v1")
        self.assertEqual((value, self.server.seen[0][0]), ({"label": "idea"}, "/i/2/v1/chat/completions"))

    def test_stops_when_the_model_does_not_answer_in_shape(self):
        run = self.run_script('ask("label", "?", {"type": "object", "required": ["a"]}, model="m")', [said("no"), said("{}")],
                              ANTHROPIC_BASE_URL="URL")
        self.assertStopped(run, "label", "has no a")

    def test_a_long_reason_stays_one_line(self):
        _, _, stopped = self.run_script('stop("a\\nb " + "x" * 9000)')
        self.assertTrue(stopped["reason"].startswith("a b x"))
        self.assertEqual(len(stopped["reason"]), 500)


if __name__ == "__main__":
    unittest.main()

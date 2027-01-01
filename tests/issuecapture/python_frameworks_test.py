"""Runs the automatic issue capture hook (ADR-20261223211542) against real frameworks.

Install them first: pip install -r tests/issuecapture/requirements.txt
"""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.error import HTTPError
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[2]
HOOK = ROOT / "guest/init/issuecapture/python"
RESEED = ROOT / "guest/init/rngpreload/python"
PYTHON = os.environ.get("ISSUE_CAPTURE_PYTHON", sys.executable)
TRACE = "4bf92f3577b34da6a3ce929d0e0e4736"

CALLS = '''
import os, urllib.request
UP = "http://127.0.0.1:%s" % os.environ.get("UPSTREAM", "1")
def calls():
    import httpx
    urllib.request.urlopen(UP + "/secret-path?token=hunter2").read()
    httpx.get(UP + "/teapot")
    raise RuntimeError("after calls")
'''

FASTAPI = CALLS + '''
from fastapi import APIRouter, FastAPI, HTTPException
from fastapi.responses import JSONResponse
app = FastAPI()
class Known(Exception): pass
@app.exception_handler(Known)
async def known(request, exc): return JSONResponse({}, status_code=502)
@app.middleware("http")
async def through(request, call_next): return await call_next(request)
@app.get("/items/{item}")
async def items(item): raise ValueError("boom 1")
@app.get("/deliberate")
def deliberate(): raise HTTPException(503, "try later")
@app.get("/client")
def client(): raise HTTPException(400, "bad input")
@app.get("/ok")
def ok(): return "ok"
@app.get("/calls")
def c(): calls()
router = APIRouter(prefix="/users/{user}")
@router.get("/orders/{order}")
def order(user, order):
    try: {}["missing"]
    except KeyError as err: raise Known("nested") from err
app.include_router(router)
'''

STARLETTE = CALLS + '''
from starlette.applications import Starlette
from starlette.exceptions import HTTPException
from starlette.responses import PlainTextResponse
from starlette.routing import Mount, Route
async def items(request): raise ValueError("boom 1")
async def deliberate(request): raise HTTPException(503, "try later")
async def client(request): raise HTTPException(400, "bad input")
async def ok(request): return PlainTextResponse("ok")
def order(request):
    try: {}["missing"]
    except KeyError as err: raise RuntimeError("nested") from err
def c(request): calls()
app = Starlette(routes=[Route("/items/{item}", items), Route("/deliberate", deliberate), Route("/client", client),
    Route("/ok", ok), Route("/calls", c), Mount("/users/{user}", app=Starlette(routes=[Route("/orders/{order}", order)]))])
'''

FLASK = CALLS + '''
from flask import Blueprint, Flask, abort
app = Flask(__name__)
class Known(Exception): pass
@app.errorhandler(Known)
def known(e): return "x", 502
@app.get("/items/<int:item>")
def items(item): raise ValueError("boom 1")
@app.get("/deliberate")
def deliberate(): abort(503)
@app.get("/client")
def client(): abort(400)
@app.get("/ok")
def ok(): return "ok"
@app.get("/calls")
def c(): calls()
users = Blueprint("users", __name__)
@users.get("/orders/<order>")
def order(user, order):
    try: {}["missing"]
    except KeyError as err: raise Known("nested") from err
app.register_blueprint(users, url_prefix="/users/<user>")
'''

DJANGO = CALLS + '''
import django
from django.conf import settings
settings.configure(ALLOWED_HOSTS=["*"], ROOT_URLCONF=__name__, SECRET_KEY="x", INSTALLED_APPS=["rest_framework"],
    REST_FRAMEWORK={"UNAUTHENTICATED_USER": None, "DEFAULT_AUTHENTICATION_CLASSES": []})
django.setup()
from django.core.exceptions import BadRequest
from django.http import HttpResponse
from django.urls import include, path
from rest_framework.exceptions import APIException
from rest_framework.views import APIView
class Later(APIException):
    status_code = 503
    default_detail = "try later"
def items(request, item): raise ValueError("boom 1")
class Deliberate(APIView):
    def get(self, request): raise Later()
def client(request): raise BadRequest("bad input")
def ok(request): return HttpResponse("ok")
def order(request, user, order):
    try: {}["missing"]
    except KeyError as err: raise RuntimeError("nested") from err
def c(request): calls()
urlpatterns = [path("items/<int:item>", items), path("deliberate", Deliberate.as_view()), path("client", client), path("ok", ok),
    path("calls", c), path("users/<user>/", include([path("orders/<order>", order)]))]
'''

WSGI_MAIN = '''
import sys
from wsgiref.simple_server import make_server, WSGIRequestHandler
class Quiet(WSGIRequestHandler):
    def log_message(self, *a): pass
server = make_server("127.0.0.1", 0, app, handler_class=Quiet)
print("PORT", server.server_port, file=sys.stderr, flush=True)
server.serve_forever()
'''

ASGI_MAIN = '''
import asyncio, socket, sys, uvicorn
sock = socket.socket(); sock.bind(("127.0.0.1", 0))
print("PORT", sock.getsockname()[1], file=sys.stderr, flush=True)
asyncio.run(uvicorn.Server(uvicorn.Config(app, log_level="critical", lifespan="off")).serve(sockets=[sock]))
'''

APPS = {
    "fastapi": (FASTAPI + ASGI_MAIN, "{%s}", "fastapi.exceptions.HTTPException", 502),
    "starlette": (STARLETTE + ASGI_MAIN, "{%s}", "starlette.exceptions.HTTPException", 500),
    "flask": (FLASK + WSGI_MAIN, "<%s>", "werkzeug.exceptions.ServiceUnavailable", 502),
    "django wsgi": (DJANGO + "from django.core.wsgi import get_wsgi_application\napp = get_wsgi_application()\n" + WSGI_MAIN,
                    "<%s>", "__main__.Later", 500),
    "django asgi": (DJANGO + "from django.core.asgi import get_asgi_application\napp = get_asgi_application()\n" + ASGI_MAIN,
                    "<%s>", "__main__.Later", 500),
}


class Upstream(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(418 if self.path == "/teapot" else 200)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def log_message(self, *args):
        pass


def environment(spool, **extra):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("PYTHON", "GREGALE"))}
    env.update(PYTHONPATH=str(HOOK), GREGALE_ISSUE_CAPTURE="1", GREGALE_ISSUE_SPOOL=str(spool), PYTHONDONTWRITEBYTECODE="1")
    env.update(extra)
    return env


def read_events(spool):
    names = sorted(Path(spool).glob("*.json"), key=lambda p: (int(p.name.split("-")[0]), int(p.name.split("-")[1])))
    return [json.loads(p.read_text()) for p in names]


class App:
    def __init__(self, source, **env):
        self.dir = Path(os.path.realpath(tempfile.mkdtemp()))
        self.spool = self.dir / "spool"
        self.spool.mkdir()
        (self.dir / "app.py").write_text(source)
        self.log = open(self.dir / "err", "w+")
        self.process = subprocess.Popen([PYTHON, "app.py"], cwd=self.dir, env=environment(self.spool, **env),
                                        stdout=subprocess.PIPE, stderr=self.log)
        deadline = time.time() + 30
        while True:
            match = re.search(r"PORT (\d+)", (self.dir / "err").read_text())
            if match:
                self.port = int(match.group(1))
                break
            if self.process.poll() is not None or time.time() > deadline:
                raise AssertionError("app did not start: " + (self.dir / "err").read_text())
            time.sleep(0.05)

    def get(self, path):
        request = Request("http://127.0.0.1:%d%s" % (self.port, path),
                          headers={"X-Faas-Request-Id": "req-" + path, "traceparent": "00-%s-00f067aa0ba902b7-01" % TRACE})
        for attempt in range(40):
            try:
                with urlopen(request, timeout=10) as response:
                    return response.status
            except HTTPError as error:
                error.close()
                return error.code
            except OSError:
                time.sleep(0.1)
        raise AssertionError("app is not reachable")

    def events(self, want):
        deadline = time.time() + 2
        while len(read_events(self.spool)) < want and time.time() < deadline:
            time.sleep(0.02)
        time.sleep(0.05)
        return read_events(self.spool)

    def close(self):
        self.process.kill()
        out = self.process.communicate()[0]
        self.log.close()
        shutil.rmtree(self.dir)
        return out


class FrameworkTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.upstream = HTTPServer(("127.0.0.1", 0), Upstream)
        threading.Thread(target=cls.upstream.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.upstream.shutdown()
        cls.upstream.server_close()

    def check(self, event, path, route, status, kind):
        self.assertEqual((event["route"], event["http_status"], event["exception_type"]), (route, status, kind))
        self.assertEqual((event["request_id"], event["trace_id"]), ("req-" + path, TRACE))
        self.assertEqual(event["frame_order"], "oldest-first")
        self.assertTrue(any(f["in_app"] and f["file"].endswith("/app.py") for f in event["frames"]))
        self.assertNotIn(str(HOOK), json.dumps(event))

    def test_frameworks(self):
        for name, (source, param, deliberate, nested_status) in APPS.items():
            with self.subTest(name):
                port = self.upstream.server_port
                app = App(source, UPSTREAM=str(port))
                try:
                    item = "<int:item>" if "<" in param else "{item}"
                    self.assertEqual(app.get("/items/42?token=hunter2"), 500)
                    self.assertEqual(app.get("/deliberate"), 503)
                    self.assertEqual(app.get("/client"), 400)
                    self.assertEqual(app.get("/missing"), 404)
                    self.assertEqual(app.get("/ok"), 200)
                    self.assertEqual(app.get("/users/42/orders/77"), nested_status)
                    self.assertEqual(app.get("/calls"), 500)
                    events = app.events(4)
                    self.assertEqual(len(events), 4, [(e["message"], e.get("route")) for e in events])
                    self.check(events[0], "/items/42?token=hunter2", "/items/" + item, 500, "builtins.ValueError")
                    self.check(events[1], "/deliberate", "/deliberate", 503, deliberate)
                    self.check(events[2], "/users/42/orders/77", "/users/%s/orders/%s" % (param % "user", param % "order"),
                               nested_status, events[2]["exception_type"])
                    self.assertEqual(events[2]["message"], "nested")
                    self.assertEqual(events[2]["causes"][0]["exception_type"], "builtins.KeyError")
                    self.assertEqual([(b["message"], b["level"]) for b in events[3]["breadcrumbs"]],
                                     [("127.0.0.1:%d 200" % port, "info"), ("127.0.0.1:%d 418" % port, "warning")])
                    self.assertNotIn("breadcrumbs", events[0])
                    for event in events:
                        event.pop("request_id")
                        self.assertNotIn("hunter2", json.dumps(event["breadcrumbs"] if "breadcrumbs" in event else event))
                finally:
                    self.assertEqual(app.close(), b"", "the hook must never write to stdout")


class ProcessTests(unittest.TestCase):
    def run_script(self, source, **env):
        with tempfile.TemporaryDirectory() as directory:
            spool = Path(directory, "spool")
            spool.mkdir()
            Path(directory, "app.py").write_text(source)
            result = subprocess.run([PYTHON, "app.py"], cwd=directory, env=environment(spool, **env),
                                    capture_output=True, text=True, timeout=30)
            return result, read_events(spool)

    def test_uncaught_exceptions_are_kept_and_still_fatal(self):
        result, events = self.run_script("raise ValueError('fatal')")
        self.assertEqual(result.returncode, 1)
        self.assertIn("ValueError: fatal", result.stderr)
        self.assertEqual([e["message"] for e in events], ["fatal"])
        self.assertNotIn("http_status", events[0])
        result, events = self.run_script(
            "import threading\nt = threading.Thread(target=lambda: 1/0)\nt.start(); t.join()\nprint('alive')")
        self.assertEqual((result.returncode, result.stdout), (0, "alive\n"))
        self.assertEqual([e["exception_type"] for e in events], ["builtins.ZeroDivisionError"])

    def test_ordinary_exits_are_not_issues(self):
        for source in ("raise SystemExit(3)", "raise KeyboardInterrupt"):
            self.assertEqual(self.run_script(source)[1], [])

    def test_app_reported_exception_is_left_to_the_sdk(self):
        self.assertEqual(self.run_script("e = ValueError('x'); e.__gregale_issue_reported__ = True\nraise e")[1], [])

    def test_sdk_crash_report_shares_the_stored_event_id(self):
        source = ("import sys\nprevious = sys.excepthook\ndef hook(kind, error, tb):\n"
                  "    print(sys._gregale_issue_store(error, tb))\n    previous(kind, error, tb)\n"
                  "sys.excepthook = hook\nraise ValueError('fatal')")
        result, events = self.run_script(source)
        self.assertEqual([e["event_id"] for e in events], [result.stdout.strip()])
        result, _ = self.run_script(source, GREGALE_ISSUE_SPOOL="/nonexistent/spool")
        self.assertEqual(result.stdout.strip(), "None")

    def test_failures_and_the_off_switch_leave_the_app_alone(self):
        result, _ = self.run_script("print('fine'); raise ValueError('x')", GREGALE_ISSUE_SPOOL="/nonexistent/spool")
        self.assertEqual((result.returncode, result.stdout), (1, "fine\n"))
        self.assertEqual(self.run_script("raise ValueError('x')", GREGALE_ISSUE_CAPTURE="0")[1], [])
        broken = "class E(Exception):\n    def __str__(self): raise RuntimeError('gotcha')\nraise E()"
        result, events = self.run_script(broken)
        self.assertEqual((result.returncode, len(events), events[0]["message"]), (1, 1, ""))

    def test_bounded_burst_and_event_size(self):
        source = ("import threading\ndef f(i): raise ValueError(i)\n"
                  "for i in range(200):\n    t = threading.Thread(target=f, args=(i,)); t.start(); t.join()\n")
        self.assertLessEqual(len(self.run_script(source)[1]), 31)
        source = ("e = None\nfor i in range(12):\n    n = ValueError('\\u00e9' * 100000)\n    n.__cause__ = e\n    e = n\nraise e")
        events = self.run_script(source)[1]
        self.assertLessEqual(len(json.dumps(events[0], ensure_ascii=False).encode()), 65536)
        self.assertTrue(events[0]["causes_incomplete"])
        events = self.run_script("def f(): f()\nf()")[1]
        self.assertEqual((events[0]["exception_type"], len(events[0]["frames"])), ("builtins.RecursionError", 32))

    def test_customer_and_platform_sitecustomize_run_once(self):
        with tempfile.TemporaryDirectory() as directory:
            Path(directory, "sitecustomize.py").write_text(
                'import os; os.environ["RUNS"] = os.environ.get("RUNS", "") + "x"\n')
            for stack in ([HOOK, directory], [RESEED, HOOK, directory], [HOOK, RESEED, directory]):
                result, events = self.run_script("import os; print(os.environ['RUNS']); raise ValueError('x')",
                                                 PYTHONPATH=os.pathsep.join(map(str, stack)))
                self.assertEqual((result.stdout, len(events)), ("x\n", 1))


if __name__ == "__main__":
    unittest.main()

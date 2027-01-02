"""Unit tests for gregale-desktop's argument checks (ADR-20261124075005 §4),
recorder (amendment 7), live view server (amendment 8), accessibility tree
(amendment 9) and desktop profiles (amendment 10).

They need no X server: they check the xdotool argv each input command
builds and the input each command refuses. The image smoke test runs the
real desktop.
"""

import contextlib
import importlib.machinery
import importlib.util
import io
import json
import os
import struct
import types
import unittest
import unittest.mock
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
_loader = importlib.machinery.SourceFileLoader("gregale_desktop", os.path.join(HERE, "gregale-desktop"))
_spec = importlib.util.spec_from_loader("gregale_desktop", _loader)
gd = importlib.util.module_from_spec(_spec)
_loader.exec_module(gd)

SIZE = (1024, 768)


def argv_for(*cli):
    args = gd.parser().parse_args(list(cli))
    return gd.xdotool_argv(args.cmd, args, SIZE)


class InputArgv(unittest.TestCase):
    def test_commands(self):
        cases = {
            ("click", "10", "20"): ["xdotool", "mousemove", "10", "20", "mousedown", "1", "sleep", "0.02", "mouseup", "1"],
            ("click", "10", "20", "--button", "right", "--double"):
                ["xdotool", "mousemove", "10", "20", "mousedown", "3", "sleep", "0.02", "mouseup", "3",
                 "sleep", "0.08", "mousedown", "3", "sleep", "0.02", "mouseup", "3"],
            ("click", "5", "6", "--triple"):
                ["xdotool", "mousemove", "5", "6", "mousedown", "1", "sleep", "0.02", "mouseup", "1",
                 "sleep", "0.08", "mousedown", "1", "sleep", "0.02", "mouseup", "1",
                 "sleep", "0.08", "mousedown", "1", "sleep", "0.02", "mouseup", "1"],
            ("move", "0", "767"): ["xdotool", "mousemove", "0", "767"],
            ("down", "--button", "middle"): ["xdotool", "mousedown", "2"],
            ("down", "--at", "7", "8"): ["xdotool", "mousemove", "7", "8", "mousedown", "1"],
            ("up",): ["xdotool", "mouseup", "1"],
            ("up", "--button", "right"): ["xdotool", "mouseup", "3"],
            ("up", "--at", "9", "10", "--button", "right"): ["xdotool", "mousemove", "9", "10", "mouseup", "3"],
            # A left release nudges a pixel and back first, to the right at
            # the left edge, so a drop target sees motion over it.
            ("up", "--at", "9", "10"): ["xdotool", "mousemove", "9", "10", "mousemove", "8", "10", "sleep", "0.05",
                                        "mousemove", "9", "10", "sleep", "0.15", "mouseup", "1"],
            ("up", "--at", "0", "10"): ["xdotool", "mousemove", "0", "10", "mousemove", "1", "10", "sleep", "0.05",
                                        "mousemove", "0", "10", "sleep", "0.15", "mouseup", "1"],
            ("up", "--at", "1023", "10"): ["xdotool", "mousemove", "1023", "10", "mousemove", "1022", "10", "sleep", "0.05",
                                           "mousemove", "1023", "10", "sleep", "0.15", "mouseup", "1"],
            ("scroll", "down"): ["xdotool", "mousedown", "5", "sleep", "0.02", "mouseup", "5"],
            ("scroll", "left", "2"): ["xdotool", "mousedown", "6", "sleep", "0.02", "mouseup", "6",
                                      "sleep", "0.03", "mousedown", "6", "sleep", "0.02", "mouseup", "6"],
            ("type", "--", "-rf /; $(reboot)"): ["xdotool", "type", "--clearmodifiers", "--delay", "8", "--", "-rf /; $(reboot)"],
            # A line break goes as Return: this xdotool types a newline as
            # Linefeed, which GTK text fields drop.
            ("type", "--", "a\nb\r\nc"): ["xdotool", "type", "--clearmodifiers", "--delay", "8", "--", "a\rb\rc"],
            ("key", "enter", "ctrl+c", "ctrl+shift+T", "+"):
                ["xdotool", "key", "--clearmodifiers", "--", "Return", "ctrl+c", "ctrl+shift+T", "plus"],
        }
        for cli, want in cases.items():
            with self.subTest(cli=cli):
                self.assertEqual(argv_for(*cli), want)

    def test_left_release_nudges_at_the_pointer(self):
        ran = []

        def fake_run(argv, capture=False):
            ran.append(argv)
            return b"X=300\nY=40\nSCREEN=0\nWINDOW=1\n" if capture else None
        saved = gd.run, gd.screen_size
        gd.run, gd.screen_size = fake_run, lambda: SIZE
        try:
            gd.dispatch(gd.parse(["up"]))
            gd.dispatch(gd.parse(["up", "--button", "right"]))
        finally:
            gd.run, gd.screen_size = saved
        self.assertEqual(ran[-2], ["xdotool", "mousemove", "300", "40", *gd.nudge(300, 40), "mouseup", "1"])
        self.assertEqual(ran[-1], ["xdotool", "mouseup", "3"])

    def test_focused_window_pid(self):
        def fake(answers):
            def run(argv, capture=False):
                answer = answers[argv[1]]
                if isinstance(answer, Exception):
                    raise answer
                return answer
            return run
        saved = gd.run
        try:
            for answers, want in [
                ({"getactivewindow": b"123\n", "getwindowpid": b"42\n"}, 42),
                ({"getactivewindow": RuntimeError("none"), "getwindowpid": b"42\n"}, None),
                ({"getactivewindow": b"123\n", "getwindowpid": RuntimeError("no _NET_WM_PID")}, gd.NO_PID),
            ]:
                gd.run = fake(answers)
                self.assertEqual(gd.focused_window_pid(), want)
        finally:
            gd.run = saved

    def test_drag_moves_in_steps(self):
        # HTML5 drag and drop in Chromium needs motion after the drag starts:
        # the pointer must reach the target in steps, not one jump.
        argv = argv_for("drag", "100", "200", "700", "500")
        self.assertEqual(argv[:8], ["xdotool", "mousemove", "100", "200", "mousedown", "1", "sleep", "0.1"])
        self.assertEqual(argv[-2:], ["mouseup", "1"])
        moves = [(int(argv[i + 1]), int(argv[i + 2])) for i, a in enumerate(argv) if a == "mousemove"][1:]
        self.assertGreaterEqual(len(moves), 10)
        self.assertEqual(moves[-1], (700, 500))
        self.assertIn((400, 350), moves)
        xs = [x for x, _ in moves[:gd.DRAG_STEPS]]
        self.assertEqual(xs, sorted(xs))
        self.assertTrue(all(abs(x - 700) <= 1 for x, _ in moves[gd.DRAG_STEPS:]))
        # A drag to the screen's left edge nudges right, not off the screen.
        self.assertNotIn("-1", argv_for("drag", "5", "5", "0", "5"))

    def test_refused(self):
        refused = [
            ("click", "1024", "0"),
            ("click", "-1", "0"),
            ("click", "1", "2", "--double", "--triple"),
            ("click", "1.5", "2"),
            ("move", "0", "768"),
            ("drag", "0", "0", "2000", "0"),
            ("down", "--at", "0", "768"),
            ("scroll", "down", "0"),
            ("scroll", "down", "51"),
            ("type", "--", "x" * (gd.TYPE_MAX_CHARS + 1)),
            ("key",),
            ("key", "ctrl+"),
            ("key", "$(reboot)"),
            ("key", "a b"),
        ]
        for cli in refused:
            with self.subTest(cli=cli):
                with self.assertRaises(gd.UsageError):
                    argv_for(*cli)

    def test_parser_refuses(self):
        for cli in (["click", "1"], ["scroll", "sideways"], ["click", "1", "2", "--button", "back"], ["nope"], []):
            with self.subTest(cli=cli):
                with self.assertRaises(gd.UsageError):
                    gd.parser().parse_args(cli)


class Resolution(unittest.TestCase):
    def test_bounds(self):
        self.assertEqual(gd.parse_resolution("1024x768"), (1024, 768))
        self.assertEqual(gd.parse_resolution("1920x1080"), (1920, 1080))
        self.assertEqual(gd.parse_resolution("640x480"), (640, 480))
        for bad in ("639x480", "1921x1080", "1024x1081", "1024*768", "01024x768", "1024x768 ", "", None):
            with self.subTest(bad=bad):
                with self.assertRaises(gd.UsageError):
                    gd.parse_resolution(bad)


class Launch(unittest.TestCase):
    def test_refuses_paths_and_options(self):
        for app in ("/bin/sh", "../x", "-x", "a b", "x;y"):
            with self.subTest(app=app):
                with self.assertRaises(gd.UsageError):
                    gd.cmd_launch(gd.parse(["launch", app]))

    def test_open_refuses_options(self):
        with self.assertRaises(gd.UsageError):
            gd.cmd_open(gd.parse(["open", "--", "--help"]))

    def test_waits_for_the_new_window_to_take_focus(self):
        # The program maps its window on the third look and focus moves to
        # it on the fourth; the window that was already there never counts.
        looks = [["1\tthunar.Thunar\tHome"], ["1\tthunar.Thunar\tHome"],
                 ["1\tthunar.Thunar\tHome", "2\tmousepad.Mousepad\tUntitled"]]
        focus = ["1", "1", "1", "2"]
        clock = [0.0]

        def lines():
            return looks[min(len(focus_seen), len(looks) - 1)]

        focus_seen = []

        def active():
            focus_seen.append(1)
            return focus[min(len(focus_seen) - 1, len(focus) - 1)]

        def sleep(d):
            clock[0] += d

        line = gd.wait_new_window({"1": "1\tthunar.Thunar\tHome"}, "mousepad", timeout=5, lines=lines, active=active, now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "2\tmousepad.Mousepad\tUntitled")
        self.assertLess(clock[0], 1)

    def test_a_program_that_reuses_its_window(self):
        # Chromium already runs: the launch opens a tab in its focused window.
        clock = [0.0]

        def sleep(d):
            clock[0] += d

        line = gd.wait_new_window({"7": "7\tchromium.Chromium\tPage"}, "chromium", timeout=8, lines=lambda: ["7\tchromium.Chromium\tPage"],
                                  active=lambda: "7", now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "7\tchromium.Chromium\tPage")
        self.assertGreaterEqual(clock[0], gd.LAUNCH_REUSE_S)
        self.assertLess(clock[0], gd.LAUNCH_REUSE_S + 0.5)

    def test_open_in_a_running_browser(self):
        # open has no program name: the browser's tab retitles its window.
        clock = [0.0]

        def sleep(d):
            clock[0] += d

        def lines():
            return ["7\tchromium.Chromium\t" + ("Page" if clock[0] < 0.5 else "Other")]

        line = gd.wait_new_window({"7": "7\tchromium.Chromium\tPage"}, timeout=8, lines=lines,
                                  active=lambda: "7", now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "7\tchromium.Chromium\tOther")
        self.assertLess(clock[0], gd.LAUNCH_REUSE_S + 0.5)

    def test_gives_up_at_the_deadline(self):
        clock = [0.0]

        def sleep(d):
            clock[0] += d

        line = gd.wait_new_window({"1": "1\tthunar.Thunar\tHome"}, timeout=2, lines=lambda: ["1\tthunar.Thunar\tHome"], active=lambda: "1",
                                  now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "")
        self.assertGreaterEqual(clock[0], 2)

    def test_waits_for_libreoffice_to_load_its_file(self):
        clock = [0.0]

        def sleep(d):
            clock[0] += d

        def lines():
            return ["5\tsoffice.Soffice\tLibreOffice 26.8" if clock[0] < 3 else
                    "5\tlibreoffice.libreoffice-calc\torders.xlsx — LibreOffice Calc"]

        line = gd.wait_new_window({}, timeout=8, lines=lines, active=lambda: "5", now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "5\tlibreoffice.libreoffice-calc\torders.xlsx — LibreOffice Calc")
        self.assertGreaterEqual(clock[0], 3)
        # One that never loads is still named at the deadline.
        clock[0] = 0.0
        line = gd.wait_new_window({}, timeout=2, lines=lines, active=lambda: "5", now=lambda: clock[0], sleep=sleep)
        self.assertEqual(line, "5\tsoffice.Soffice\tLibreOffice 26.8")
        # A dialog of its own is a window like any other.
        clock[0] = 0.0
        line = gd.wait_new_window({}, timeout=2, lines=lambda: ["5\tsoffice.Soffice\tText Import - [b.csv]"], active=lambda: "5",
                                  now=lambda: clock[0], sleep=sleep)
        self.assertIn("Text Import", line)
        self.assertEqual(clock[0], 0.0)

    def test_launch_expands_home(self):
        home = os.path.expanduser("~")
        self.assertEqual(gd.launch_arg("~/Projects"), home + "/Projects")
        self.assertEqual(gd.launch_arg("~"), home)
        for kept in ("~root", "a~/b", "--x=~/y", "https://example.com/~u"):
            self.assertEqual(gd.launch_arg(kept), kept)

    def test_launch_args_after_dashes(self):
        args = gd.parse(["launch", "chromium", "--", "--incognito", "https://example.com"])
        self.assertEqual(args.args, ["--incognito", "https://example.com"])


class Processes(unittest.TestCase):
    def test_vnc_is_loopback_and_view_only_takes_no_input(self):
        procs = dict(gd.desktop_processes())
        self.assertIn("-localhost", procs["x11vnc"])
        self.assertNotIn("-viewonly", procs["x11vnc"])
        self.assertIn("-viewonly", procs["x11vnc-viewonly"])
        # Amendment 8: the input port shares CLIPBOARD only, the view-only
        # port no selection at all.
        self.assertIn("-noprimary", procs["x11vnc"])
        self.assertNotIn("-nosel", procs["x11vnc"])
        self.assertIn("-nosel", procs["x11vnc-viewonly"])
        self.assertEqual(procs["novnc"][-5:], ["view", "--listen", "6080", "--vnc", "5900"])
        self.assertEqual(procs["novnc-viewonly"][-6:], ["view", "--listen", "6081", "--vnc", "5901", "--view-only"])
        args = gd.parse(procs["novnc-viewonly"][procs["novnc-viewonly"].index("view"):])
        self.assertEqual((args.listen, args.vnc, args.view_only), (6081, 5901, True))


class ViewFiles(unittest.TestCase):
    """The live view's file drop (ADR-20261124075005 amendment 8)."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = os.path.join(self.tmp.name, "Desktop")

    def tearDown(self):
        self.tmp.cleanup()

    def store(self, name, data, length=None):
        import io
        return gd.store_upload(self.dir, name, io.BytesIO(data), len(data) if length is None else length)

    def test_file_names(self):
        for ok in ("report.pdf", "a b (1).txt", "ünïcode.md", "x" * 255):
            self.assertEqual(gd.check_file_name(ok), ok)
        for bad in ("", ".", "..", ".bashrc", "a/b", "a\\b", "a\nb", "a\x7fb", "x" * 256, "é" * 128):
            with self.assertRaises(gd.UsageError, msg=repr(bad)):
                gd.check_file_name(bad)

    def test_taken_names_are_numbered(self):
        self.assertEqual(self.store("notes.txt", b"one"), "notes.txt")
        self.assertEqual(self.store("notes.txt", b"two"), "notes (2).txt")
        self.assertEqual(self.store("notes.txt", b"three"), "notes (3).txt")
        with open(os.path.join(self.dir, "notes (2).txt"), "rb") as f:
            self.assertEqual(f.read(), b"two")
        self.assertEqual(sorted(os.listdir(self.dir)), ["notes (2).txt", "notes (3).txt", "notes.txt"])

    def test_numbered_names_stay_in_bound(self):
        names = gd.numbered_names("x" * 251 + ".txt")
        next(names)
        second = next(names)
        self.assertTrue(second.endswith(" (2).txt"))
        self.assertLessEqual(len(second.encode()), gd.FILE_NAME_MAX_BYTES)

    def test_short_or_large_upload_leaves_nothing(self):
        with self.assertRaises(gd.UsageError):
            self.store("cut.bin", b"abc", length=10)
        with self.assertRaises(gd.UsageError):
            self.store("huge.bin", b"", length=gd.UPLOAD_MAX_BYTES + 1)
        self.assertEqual(os.listdir(self.dir), [])

    def test_upload_limit_is_workspace_write_limit(self):
        self.assertEqual(gd.UPLOAD_MAX_BYTES, 1 << 30)  # sandboxproto.MaxWriteBytes

    def test_list_and_open(self):
        self.store("b.txt", b"bb")
        self.store("a.txt", b"a")
        os.mkdir(os.path.join(self.dir, "folder"))
        with open(os.path.join(self.dir, ".hidden"), "w", encoding="utf-8"):
            pass
        os.symlink("/etc/passwd", os.path.join(self.dir, "link"))
        files = gd.list_desktop_files(self.dir)
        self.assertEqual([(f["name"], f["size"]) for f in files], [("a.txt", 1), ("b.txt", 2)])
        f, size = gd.open_desktop_file(self.dir, "b.txt")
        with f:
            self.assertEqual((f.read(), size), (b"bb", 2))
        with self.assertRaises(OSError):
            gd.open_desktop_file(self.dir, "link")
        with self.assertRaises(gd.UsageError):
            gd.open_desktop_file(self.dir, "folder")
        with self.assertRaises(gd.UsageError):
            gd.open_desktop_file(self.dir, "../Desktop/a.txt")
        self.assertEqual(gd.list_desktop_files(os.path.join(self.tmp.name, "none")), [])

    def test_cross_site_refusal(self):
        cases = [
            ({}, True),
            ({"X-Desktop-View": "0"}, True),
            ({"X-Desktop-View": "1"}, False),
            ({"X-Desktop-View": "1", "Host": "p.example", "Origin": "https://p.example"}, False),
            ({"X-Desktop-View": "1", "Host": "P.example", "Origin": "https://p.EXAMPLE"}, False),
            ({"X-Desktop-View": "1", "Host": "p.example", "Origin": "https://evil.example"}, True),
            ({"X-Desktop-View": "1", "Host": "p.example", "Origin": "null"}, True),
        ]
        for headers, refused in cases:
            self.assertEqual(gd.cross_site_refusal(headers) is not None, refused, headers)

    def test_caps(self):
        self.assertEqual(gd.view_caps(True), {"input": False, "clipboard": False, "files": False})
        self.assertEqual(gd.view_caps(False)["upload_max_bytes"], gd.UPLOAD_MAX_BYTES)


def websockify_installed():
    return importlib.util.find_spec("websockify") is not None


@unittest.skipUnless(websockify_installed(), "the view server needs websockify (the desktop image has it)")
class ViewServer(unittest.TestCase):
    """The view handler's /gregale/ routes over real HTTP."""

    def setUp(self):
        import http.server
        import tempfile
        import threading
        self.tmp = tempfile.TemporaryDirectory()
        self.saved_home = os.environ.get("HOME")
        os.environ["HOME"] = self.tmp.name
        self.servers = {}
        for view_only in (False, True):
            srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), gd.view_handler_class())
            srv.gregale_view_only = view_only
            threading.Thread(target=srv.serve_forever, daemon=True).start()
            self.servers[view_only] = srv

    def tearDown(self):
        for srv in self.servers.values():
            srv.shutdown()
            srv.server_close()
        os.environ["HOME"] = self.saved_home
        self.tmp.cleanup()

    def call(self, path, body=None, headers=None, view_only=False):
        import json
        import urllib.error
        import urllib.request
        port = self.servers[view_only].server_address[1]
        req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", data=body, headers=headers or {},
                                     method="POST" if body is not None else "GET")
        try:
            with urllib.request.urlopen(req, timeout=10) as r:
                data = r.read()
                return r.status, (json.loads(data) if r.headers.get("Content-Type") == "application/json" else data), r.headers
        except urllib.error.HTTPError as e:
            with e:
                return e.code, json.loads(e.read()), e.headers

    def test_drop_list_download(self):
        ok = {"X-Desktop-View": "1"}
        status, body, _ = self.call("/gregale/upload?name=r%C3%A9sum%C3%A9.txt", b"hello", ok)
        self.assertEqual((status, body["name"]), (201, "résumé.txt"))
        self.assertEqual(body["path"], os.path.join(self.tmp.name, "Desktop", "résumé.txt"))
        status, body, _ = self.call("/gregale/upload?name=r%C3%A9sum%C3%A9.txt", b"again", ok)
        self.assertEqual(body["name"], "résumé (2).txt")
        status, body, _ = self.call("/gregale/files", headers=ok)
        self.assertEqual([f["name"] for f in body["files"]], ["résumé (2).txt", "résumé.txt"])
        status, data, headers = self.call("/gregale/files/r%C3%A9sum%C3%A9.txt", headers=ok)
        self.assertEqual((status, data), (200, b"hello"))
        self.assertIn("attachment", headers["Content-Disposition"])
        self.assertEqual(self.call("/gregale/files/nope.txt", headers=ok)[0], 404)

    def test_refusals(self):
        ok = {"X-Desktop-View": "1"}
        self.assertEqual(self.call("/gregale/upload?name=a.txt", b"x")[0], 403)
        self.assertEqual(self.call("/gregale/files")[0], 403)
        cross = dict(ok, Origin="https://evil.example")
        self.assertEqual(self.call("/gregale/upload?name=a.txt", b"x", cross)[0], 403)
        self.assertEqual(self.call("/gregale/upload?name=.profile", b"x", ok)[0], 400)
        self.assertEqual(self.call("/gregale/upload?name=..%2Fescape", b"x", ok)[0], 400)
        self.assertEqual(self.call("/gregale/upload?name=a.txt", b"x", ok, view_only=True)[0], 403)
        self.assertEqual(self.call("/gregale/files", headers=ok, view_only=True)[0], 403)
        self.assertFalse(os.path.exists(os.path.join(self.tmp.name, "escape")))

    def test_caps(self):
        self.assertTrue(self.call("/gregale/caps")[1]["input"])
        self.assertFalse(self.call("/gregale/caps", view_only=True)[1]["input"])


class Clipboard(unittest.TestCase):
    def setUp(self):
        self.calls = []
        self.saved = gd.subprocess.run

        class Out:
            returncode = 0
            stdout = b"copied"

        def fake(argv, **kw):
            self.calls.append((argv, kw.get("input")))
            return Out()

        gd.subprocess.run = fake

    def tearDown(self):
        gd.subprocess.run = self.saved

    def test_set_and_get(self):
        gd.dispatch(gd.parse(["clipboard", "set", "--", "--not-a-flag"]))
        self.assertEqual(self.calls[-1], (["xclip", "-selection", "clipboard", "-i"], b"--not-a-flag"))
        import contextlib
        import io
        out = io.TextIOWrapper(io.BytesIO())
        with contextlib.redirect_stdout(out):
            gd.dispatch(gd.parse(["clipboard", "get"]))
        self.assertEqual(self.calls[-1][0], ["xclip", "-selection", "clipboard", "-o"])
        out.flush()
        self.assertEqual(out.buffer.getvalue(), b"copied")

    def test_refused(self):
        for argv in (["clipboard", "set"], ["clipboard", "get", "x"], ["clipboard", "cut"],
                     ["clipboard", "set", "--", "x" * (gd.TYPE_MAX_CHARS + 1)]):
            with self.assertRaises(gd.UsageError, msg=argv):
                gd.dispatch(gd.parse(argv))
        self.assertEqual(self.calls, [])


class FakeNode:
    """An accessible element for the tree tests."""

    def __init__(self, role, name="", box=(0, 0, 100, 20), states=("showing",), actions=(), value="", children=(),
                 editable=False):
        self.r, self.n, self.b, self.s = role, name, box, set(states)
        self.a, self.v, self.kids, self.editable = list(actions), value, list(children), editable
        self.done, self.focused_now, self.text = [], False, None

    def role(self):
        return self.r

    def name(self):
        return self.n

    def child_count(self):
        return len(self.kids)

    def child(self, i):
        return self.kids[i]

    def states(self):
        return self.s

    def box(self):
        return self.b

    def actions(self):
        return self.a

    def value(self):
        return self.v

    def do_action(self, i):
        self.done.append(self.a[i])
        return True

    def grab_focus(self):
        self.focused_now = True
        return True

    def set_text(self, text):
        if not self.editable:
            return False
        self.text = text
        return True


class FakeSheet(FakeNode):
    """A spreadsheet: more cells than a tree walks, a few on the screen."""

    def __init__(self, cells, rows, columns):
        super().__init__("table", "Sheet orders", (36, 200, 900, 480), ("showing", "editable", "focusable"))
        self.cells, self.rows, self.columns, self.asked = cells, rows, columns, []

    def child_count(self):
        return 2**31 - 1

    def child(self, i):
        raise AssertionError("a sheet's cells are not its children by index")

    def visible_cells(self, _screen):
        return self.rows, self.columns

    def cell(self, row, column):
        self.asked.append((row, column))
        return self.cells.get((row, column)) or FakeNode("table cell", "empty", (0, 0, 80, 17), ("showing", "editable"))


class Tree(unittest.TestCase):
    """The accessibility tree and element actions (ADR-20261124075005
    amendment 9), on fake elements: the image smoke test reads a real one."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self.saved_file = gd.TREE_FILE
        gd.TREE_FILE = os.path.join(self.tmp.name, "tree.json")
        self.save = FakeNode("push button", "Save", (10, 40, 80, 24), ("showing", "focusable"), ["click"])
        self.field = FakeNode("text", "Name", (10, 70, 200, 24), ("showing", "focusable", "editable", "focused"),
                              value="Ada", editable=True)
        self.secret = FakeNode("password text", "Password", (10, 100, 200, 24), ("showing", "editable"), value="hunter2")
        hidden = FakeNode("push button", "Hidden", states=())
        offscreen = FakeNode("push button", "Far", (5000, 5000, 10, 10))
        filler = FakeNode("filler", "", children=[self.save, self.field, self.secret, hidden, offscreen])
        self.frame = FakeNode("frame", "Editor", (0, 0, 1024, 768), ("showing", "active"), children=[filler])
        other = FakeNode("frame", "Other", (0, 0, 1024, 768), ("showing",))
        self.app = FakeNode("application", "mousepad", children=[other, self.frame])
        self.apps = [(42, "mousepad", self.app), (7, "xfce4-panel", FakeNode("application", "xfce4-panel"))]

    def tearDown(self):
        gd.TREE_FILE = self.saved_file
        self.tmp.cleanup()

    def tree(self, *argv, active_pid=42):
        import contextlib
        import io
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_tree(gd.parse(["tree", *argv]), apps=self.apps, active_pid=active_pid, screen=(1024, 768))
        return out.getvalue().splitlines()

    def element(self, *argv, xdo=None):
        import contextlib
        import io
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_element(gd.parse(["element", *argv]), apps=self.apps, screen=(1024, 768),
                           xdo=(xdo if xdo is not None else []).append)
        return out.getvalue().strip()

    def test_tree_lists_the_active_window(self):
        lines = self.tree()
        self.assertEqual(lines, [
            "screen 1024x768, 4 elements",
            '[1] frame "Editor" @0,0 1024x768',
            '  [2] push button "Save" @10,40 80x24 actions=click',
            '  [3] text "Name" @10,70 200x24 value="Ada" focused editable',
            '  [4] password text "Password" @10,100 200x24 editable',
        ])

    def test_scope_all_and_app_filter(self):
        lines = self.tree("--scope", "all")
        self.assertIn("# mousepad (pid 42)", lines)
        self.assertIn('[1] frame "Other" @0,0 1024x768', lines)
        self.assertNotIn("# xfce4-panel (pid 7)", lines)  # it shows no window
        with self.assertRaises(RuntimeError):
            self.tree("--scope", "all", "--app", "panel")
        # With no window focused the tree falls back to every program.
        with self.assertRaisesRegex(RuntimeError, "screenshot"):
            self.tree(active_pid=gd.NO_PID)  # focused, but no pid: not a fallback
        lines = self.tree(active_pid=None)
        self.assertRegex(lines[0], r"^screen 1024x768, \d+ elements$")
        self.assertIn("# mousepad (pid 42)", lines)
        self.assertEqual(lines[-1], "(no window is focused, so this is every program's tree)")
        with self.assertRaises(RuntimeError):
            self.tree(active_pid=999)
        with self.assertRaises(gd.UsageError):
            self.tree("--scope", "screen")

    def test_truncates(self):
        many = FakeNode("list", "", children=[FakeNode("list item", f"item {i}") for i in range(500)])
        self.apps = [(42, "big", FakeNode("application", "big", children=[FakeNode("frame", "Big", children=[many],
                                                                                  states=("showing", "active"))]))]
        lines = self.tree()
        self.assertEqual(lines[0], f"screen 1024x768, {gd.TREE_MAX_ELEMENTS} elements")
        self.assertTrue(lines[-1].startswith("(truncated"))
        self.assertIn("--scope window", lines[-1])
        # Fallen back from window scope, it does not send the caller back there.
        lines = self.tree(active_pid=None)
        self.assertEqual(lines[-2], f"(truncated at {gd.TREE_MAX_ELEMENTS} elements; narrow it with --app)")
        self.assertEqual(lines[-1], "(no window is focused, so this is every program's tree)")

    def test_element_actions(self):
        self.tree()
        self.assertEqual(self.element("2", "click"), '[2] push button "Save": click (accessibility)')
        self.assertEqual(self.save.done, ["click"])
        xdo = []
        self.assertEqual(self.element("2", "mouse_click", xdo=xdo), '[2] push button "Save": clicked at 50,52')
        self.assertEqual(xdo, [["xdotool", "mousemove", "50", "52", "click", "1"]])
        self.element("3", "click", xdo=xdo)  # no click action: the mouse
        self.assertEqual(xdo[-1][2:4], ["110", "82"])
        self.assertEqual(self.element("3", "set_text", "--", "Grace"), '[3] text "Name": text set')
        self.assertEqual(self.field.text, "Grace")
        self.element("3", "focus")
        self.assertTrue(self.field.focused_now)
        self.save.a = ["press", "Expand or contract"]
        self.element("2", "expand_or_contract")
        self.assertEqual(self.save.done[-1], "Expand or contract")

    def test_sheet_lists_the_cells_on_screen(self):
        # Rows past 131,072 have no index that fits the bus (amendment 28).
        far = 199_999
        name = FakeNode("table cell", "A200000", (36, 200, 80, 20), ("showing", "editable"), value="Apple")
        price = FakeNode("table cell", "C200001", (200, 220, 80, 20), ("showing", "editable"), value="1.2")
        empty = FakeNode("table cell", "B200000", (116, 200, 80, 20), ("showing", "editable", "focused"))
        sheet = FakeSheet({(far, 0): name, (far, 1): empty, (far + 1, 2): price}, range(far, far + 3), range(3))
        self.apps = [(42, "soffice", FakeNode("application", "soffice", children=[sheet]))]
        lines = self.tree()
        self.assertEqual([line.split("@")[0].strip() for line in lines if "table cell" in line],
                         ['[2] table cell "A200000"', '[3] table cell "B200000"', '[4] table cell "C200001"'])
        self.assertIn("empty or off the screen are not listed", "\n".join(lines))
        self.assertEqual(len(sheet.asked), 9)
        # A cell is set by typing over it: ctrl+a would select the sheet, and
        # clearing it then would empty every cell.
        xdo = []
        self.assertEqual(self.element("4", "set_text", "--", "2.5", xdo=xdo), '[4] table cell "C200001": cell set')
        self.assertEqual(xdo, [["xdotool", "mousemove", "240", "230", "click", "1"],
                               ["xdotool", "type", "--clearmodifiers", "--delay", "8", "--", "2.5"],
                               ["xdotool", "key", "--clearmodifiers", "Return"]])
        xdo = []
        self.element("2", "set_text", "--", "", xdo=xdo)
        self.assertEqual(xdo[-1], ["xdotool", "key", "--clearmodifiers", "Delete"])
        self.assertNotIn("ctrl+a", str(xdo))

    def test_boxes_in_a_pane_libreoffice_misplaces(self):
        class Acc:
            def __init__(self, role, box, *kids):
                self.role, self.rect, self.kids = role, box, kids

            def get_role_name(self):
                return self.role

            def get_child_at_index(self, i):
                return self.kids[i]

            def get_interfaces(self):
                return ["Component"]

        class At:
            class CoordType:
                SCREEN = 0

            class Component:
                @staticmethod
                def get_extents(acc, _kind):
                    return types.SimpleNamespace(**dict(zip(("x", "y", "width", "height"), acc.rect)))

        def cell_box(pane):
            cell = Acc("table cell", (36, 226, 44, 17))
            around = Acc("panel", (0, 78, 1024, 690), Acc("root pane", pane, Acc("panel", (0, 129, 1024, 587), cell)))
            return gd.A11yNode(around, At).child(0).child(0).child(0).box()

        self.assertEqual(cell_box((0, 51, 1024, 690)), (36, 253, 44, 17))
        self.assertEqual(cell_box((0, 78, 1024, 690)), (36, 226, 44, 17))  # in its place
        self.assertEqual(cell_box((0, 51, 1024, 600)), (36, 226, 44, 17))  # not one that fills it

    def test_element_refusals(self):
        self.tree()
        with self.assertRaises(RuntimeError):
            self.element("9", "click")  # not in the tree
        with self.assertRaises(RuntimeError):
            self.element("2", "toggle")  # not one of its actions
        with self.assertRaises(RuntimeError):
            self.element("2", "set_text", "--", "x")  # not editable
        # Editable but without EditableText, as Chromium's fields: focus,
        # select all and type.
        xdo = []
        self.assertEqual(self.element("4", "set_text", "--", "s3cret", xdo=xdo), '[4] password text "Password": text typed')
        self.assertEqual(xdo, [["xdotool", "key", "--clearmodifiers", "ctrl+a"],
                               ["xdotool", "type", "--clearmodifiers", "--delay", "8", "--", "s3cret"]])
        for argv in (("x", "click"), ("0", "click"), ("2", "do;rm"), ("2", "-x"), ("3", "set_text"), ("2", "click", "--", "x"),
                     ("3", "set_text", "--", "x" * (gd.TYPE_MAX_CHARS + 1))):
            with self.assertRaises(gd.UsageError, msg=argv):
                self.element(*argv)
        self.save.n = "Save as"
        with self.assertRaisesRegex(RuntimeError, "changed"):
            self.element("2", "click")
        self.app.kids[1].kids = []
        with self.assertRaisesRegex(RuntimeError, "gone"):
            self.element("3", "focus")
        self.apps = self.apps[1:]
        with self.assertRaisesRegex(RuntimeError, "exited"):
            self.element("3", "focus")

    def test_chromium_noise(self):
        # Chromium gives every element doDefault and showContextMenu and
        # stands U+FFFC in a container's text for each child.
        go = FakeNode("push button", "Go", (10, 40, 30, 20), actions=["press", "showContextMenu"], value="￼")
        panel = FakeNode("panel", "", (0, 0, 500, 500), actions=["doDefault", "showContextMenu"], value="￼￼",
                         children=[go])
        frame = FakeNode("frame", "Page", (0, 0, 500, 500), ("showing", "active"), children=[panel])
        self.apps = [(42, "Chromium", FakeNode("application", "Chromium", children=[frame]))]
        self.assertEqual(self.tree()[1:], ['[1] frame "Page" @0,0 500x500', '  [2] push button "Go" @10,40 30x20 actions=press'])
        self.assertEqual(self.element("2", "click"), '[2] push button "Go": press (accessibility)')

    def test_act_runs_tree_and_element(self):
        self.assertIn("tree", gd.ACT_COMMANDS)
        self.assertIn("element", gd.ACT_COMMANDS)


class Timeline(unittest.TestCase):
    """Amendment 21: only the start and its first wait record steps."""

    def setUp(self):
        import tempfile  # noqa: PLC0415

        self.dir = tempfile.mkdtemp()
        self.saved = gd.LOG_DIR, gd.TIMELINE, gd._timing, set(gd._marked)
        gd.LOG_DIR, gd.TIMELINE = self.dir, os.path.join(self.dir, "timeline")

    def tearDown(self):
        gd.LOG_DIR, gd.TIMELINE, gd._timing, marked = self.saved
        gd._marked.clear()
        gd._marked.update(marked)

    def new_process(self):
        gd._timing = False
        gd._marked.clear()

    def events(self):
        with open(gd.TIMELINE) as f:
            return [line.split()[0] for line in f]

    def test_records_until_ready_then_nothing(self):
        self.new_process()
        gd.start_timing()
        gd.mark("start")
        gd.mark("start")
        self.new_process()
        gd.start_timing()
        gd.mark("wait")
        gd.mark("ready")
        # A later wait, profile-load or prewarm's checks.
        self.new_process()
        gd.start_timing()
        gd.mark("wait")
        self.new_process()
        gd.mark("wait-x")
        self.assertEqual(self.events(), ["start", "wait", "ready"])


class Wait(unittest.TestCase):
    def run_wait(self, answers, *cli):
        calls = []

        def ready():
            calls.append(1)
            return answers[min(len(calls), len(answers)) - 1]
        real, gd.desktop_ready = gd.desktop_ready, ready
        try:
            gd.cmd_wait(gd.parser().parse_args(["wait", *cli]))
            return len(calls), 0
        except SystemExit as e:
            return len(calls), e.code
        finally:
            gd.desktop_ready = real

    def test_waits_until_ready(self):
        self.assertEqual(self.run_wait([False, False, True]), (3, 0))

    def test_timeout_zero_checks_once(self):
        self.assertEqual(self.run_wait([False], "--timeout", "0"), (1, 1))

    def test_default_stays_under_guest_init_attempt_bound(self):
        self.assertLess(gd.parser().parse_args(["wait"]).timeout, 10)


def x_setup(byte_order=0, bpp=32, masks=(0xFF0000, 0xFF00, 0xFF), visual=0x21):
    """A connection setup body for one 1280x800 depth-24 screen."""
    vendor = b"The X.Org Foundation"
    out = struct.pack("<IIIIHHBBBBBBBB", 12101011, 0x200000, 0x1FFFFF, 256, len(vendor), 65535, 1, 2,
                      byte_order, 0, 32, 32, 8, 255) + b"\0" * 4
    out += vendor + b"\0" * (-len(vendor) % 4)
    out += struct.pack("<BBBxxxxx", 1, 1, 32) + struct.pack("<BBBxxxxx", 24, bpp, 32)
    out += struct.pack("<IIIIIHHHHHHIBBBB", 0x1E3, 0x20, 0xFFFFFF, 0, 0, 1280, 800, 338, 211, 1, 1,
                       visual, 0, 0, 24, 2)
    out += struct.pack("<BxHxxxx", 1, 0)
    out += struct.pack("<BxHxxxx", 24, 2)
    out += struct.pack("<IBBHIIIxxxx", 0x20, 4, 8, 256, 0xFF, 0xFF00, 0xFF0000)
    out += struct.pack("<IBBHIIIxxxx", 0x21, 4, 8, 256, *masks)
    return out


class Screenshot(unittest.TestCase):
    def test_setup(self):
        scr = gd.XScreen(None, x_setup())
        self.assertEqual((scr.root, scr.width, scr.height, scr.xrgb), (0x1E3, 1280, 800, True))
        for name, setup in {"big-endian": x_setup(byte_order=1), "24 bpp": x_setup(bpp=24),
                            "BGR": x_setup(masks=(0xFF, 0xFF00, 0xFF0000)),
                            "other visual": x_setup(visual=0x20)}.items():
            with self.subTest(name):
                self.assertFalse(gd.XScreen(None, setup).xrgb)

    def test_png(self):
        # Two pixels, B G R x in memory: red then blue.
        rgb = gd.xrgb_to_rgb(bytes([0, 0, 255, 0, 255, 0, 0, 0]), 2)
        self.assertEqual(bytes(rgb), bytes([255, 0, 0, 0, 0, 255]))
        png = gd.png_bytes(2, 1, rgb)
        self.assertTrue(png.startswith(b"\x89PNG\r\n\x1a\n"))
        chunks, off = {}, 8
        while off < len(png):
            n, kind = struct.unpack_from(">I4s", png, off)
            data = png[off + 8:off + 8 + n]
            self.assertEqual(struct.unpack_from(">I", png, off + 8 + n)[0], zlib.crc32(kind + data))
            chunks[kind] = data
            off += 12 + n
        self.assertEqual(struct.unpack(">IIBBBBB", chunks[b"IHDR"]), (2, 1, 8, 2, 0, 0, 0))
        self.assertEqual(zlib.decompress(chunks[b"IDAT"]), b"\x00" + bytes(rgb))
        self.assertEqual(chunks[b"IEND"], b"")


class ScrollAt(unittest.TestCase):
    def test_moves_first(self):
        args = gd.parse(["scroll", "down", "2", "--at", "5", "6"])
        argv = gd.xdotool_argv("scroll", args, (100, 100))
        self.assertEqual(argv[:4], ["xdotool", "mousemove", "5", "6"])
        self.assertEqual(argv.count("mousedown"), 2)


class Act(unittest.TestCase):
    def setUp(self):
        self.ran = []
        self.saved = (gd.run, gd.screen_size, gd.time.sleep, gd.x_screen)
        gd.run = lambda argv, capture=False: (self.ran.append(argv), b"\xff\xd8jpeg" if capture else None)[1]
        gd.screen_size = lambda: (1024, 768)
        gd.time.sleep = lambda s: self.ran.append(["sleep", round(s, 2)])

        # No X server, whatever the host runs: settle falls back to sleeping.
        def no_x(timeout=10):
            raise FileNotFoundError("no X server in the test")
        gd.x_screen = no_x

    def tearDown(self):
        gd.run, gd.screen_size, gd.time.sleep, gd.x_screen = self.saved

    def test_click_then_screenshot(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "shot.jpg")
            self.assertEqual(gd.main(["act", "--settle-ms", "250", "--screenshot", path, "--", "click", "10", "20"]), 0)
            with open(path, "rb") as f:
                self.assertEqual(f.read(), b"\xff\xd8jpeg")
            self.assertEqual(os.stat(path).st_mode & 0o777, 0o600)
        self.assertEqual(self.ran[0][:4], ["xdotool", "mousemove", "10", "20"])
        self.assertEqual(self.ran[1], ["sleep", 0.25])
        self.assertEqual(self.ran[2][:4], ["import", "-silent", "-window", "root"])

    def test_screenshot_only(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(gd.main(["act", "--screenshot", os.path.join(d, "s.jpg")]), 0)
        self.assertEqual([argv[0] for argv in self.ran], ["sleep", "import"])

    def settle_with(self, frames, bound, before=None, idle=None):
        """Runs settle over frames (one per capture, the last repeating) on
        a fake clock; returns the seconds it waited."""
        clock, seen = [0.0], [0]

        def capture():
            seen[0] += 1
            return frames[min(seen[0] - 1, len(frames) - 1)]

        def sleep(d):
            clock[0] += d

        gd.settle(bound, before=before, capture=capture, now=lambda: clock[0], sleep=sleep, idle=idle)
        return clock[0]

    def test_settle_ends_an_unchanged_pointer_action_at_its_idle_bound(self):
        # Amendment 16: a click that changed nothing ends at idle, not the bound.
        for cmd, idle in (("scroll", 0.25), ("click", 0.45)):
            self.assertEqual(gd.SETTLE_POINTER_IDLE_S[cmd], idle)
            waited = self.settle_with([b"a"], 0.5, before=gd.zlib.crc32(b"a"), idle=idle)
            self.assertGreaterEqual(waited, idle)
            self.assertLess(waited, idle + 2 * gd.SETTLE_POLL_S)
        self.assertNotIn("key", gd.SETTLE_POINTER_IDLE_S)

    def test_settle_idle_does_not_cut_a_change_short(self):
        # The click draws at 200 ms: the quiet time after it still counts.
        frames = [b"a"] * 11 + [b"b"]
        waited = self.settle_with(frames, 2.0, before=gd.zlib.crc32(b"a"), idle=gd.SETTLE_POINTER_IDLE_S["move"])
        self.assertGreaterEqual(waited, 0.2 + gd.SETTLE_QUIET_S)

    def wait_quiet(self, max_ms, changes):
        """The seconds wait-quiet takes on a fake clock when the screen
        changes at changes, seconds from its start."""
        clock = [0.0]
        settle = gd.settle

        def sleep(d):
            clock[0] += d

        gd.settle = lambda bound, **kw: settle(bound, now=lambda: clock[0], sleep=sleep, **kw,
                                               capture=lambda: b"%d" % sum(1 for c in changes if c <= clock[0]))
        try:
            self.assertEqual(gd.main(["wait-quiet", "--max-ms", str(max_ms)]), 0)
        finally:
            gd.settle = settle
        return clock[0]

    def test_wait_quiet(self):
        # ADR-20261215080439 amendment 11.
        slack = 3 * gd.SETTLE_POLL_S
        for name, changes, want in (
                ("a still screen", [], gd.WAIT_QUIET_LEAST_S),
                ("a change at once", [0.1], gd.WAIT_QUIET_LEAST_S),
                ("a change late in the least time", [0.7], 0.7 + gd.WAIT_QUIET_S),
                ("a page that loads for 3 s", [i * 0.04 for i in range(76)], 3.0 + gd.WAIT_QUIET_S),
                ("a blinking text cursor", [0.3 + i * 0.5 for i in range(20)], 1.2),
                ("a screen that never holds still", [i * 0.1 for i in range(100)], 5.0)):
            with self.subTest(name):
                waited = self.wait_quiet(5000, changes)
                self.assertGreaterEqual(waited, want - 1e-6)
                self.assertLess(waited, want + slack)
        self.assertAlmostEqual(self.wait_quiet(300, []), 0.3, places=6)

    def test_wait_quiet_without_the_x_server_waits_it_all(self):
        self.assertEqual(gd.main(["wait-quiet", "--max-ms", "3000"]), 0)
        self.assertEqual(self.ran, [["sleep", 3.0]])

    def test_wait_quiet_bounds_its_time(self):
        for ms in ("-1", "30001"):
            self.assertEqual(gd.main(["wait-quiet", "--max-ms", ms]), 2)

    def test_settle_answers_its_last_frame(self):
        clock, frames = [0.0], [b"a", b"b", b"c"]

        def capture():
            return frames.pop(0) if len(frames) > 1 else frames[0]

        def sleep(d):
            clock[0] += d
        self.assertEqual(gd.settle(0.5, capture=capture, now=lambda: clock[0], sleep=sleep), b"c")
        self.assertIsNone(gd.settle(0, capture=capture))

    def test_settled_image_makes_a_png_from_the_frame(self):
        shot = gd.SettledImage(None)
        shot.scr = (2, 1, True)
        png = shot.image(bytes([3, 2, 1, 0, 6, 5, 4, 0]))
        self.assertEqual(png[:8], b"\x89PNG\r\n\x1a\n")
        raw = gd.zlib.decompress(png[png.index(b"IDAT") + 4:png.index(b"IEND") - 8])
        self.assertEqual(raw, bytes([0, 1, 2, 3, 4, 5, 6]))
        self.assertEqual(self.ran, [])

    def test_settled_image_without_a_frame_reads_the_screen(self):
        shot = gd.SettledImage(60)
        self.assertEqual(shot.image(None), b"\xff\xd8jpeg")
        self.assertEqual(self.ran[-1][:6], ["import", "-silent", "-window", "root", "-quality", "60"])

    def test_settle_counts_a_draw_done_before_its_first_sample(self):
        # The command drew before settle began: the screen differs from the
        # frame before the command, so only the quiet time is waited.
        waited = self.settle_with([b"b"], 0.5, before=gd.zlib.crc32(b"a"))
        self.assertGreaterEqual(waited, gd.SETTLE_QUIET_S)
        self.assertLess(waited, gd.SETTLE_QUIET_S + 2 * gd.SETTLE_POLL_S)

    def test_settle_waits_the_bound_when_the_command_changed_nothing(self):
        self.assertAlmostEqual(self.settle_with([b"a"], 0.5, before=gd.zlib.crc32(b"a")), 0.5, places=6)

    def test_settle_catches_a_late_first_draw_after_an_unchanged_before(self):
        frames = [b"a"] * 16 + [b"b"]
        waited = self.settle_with(frames, 2.0, before=gd.zlib.crc32(b"a"))
        self.assertGreaterEqual(waited, 0.3 + gd.SETTLE_QUIET_S)
        self.assertLess(waited, 0.3 + gd.SETTLE_QUIET_S + 4 * gd.SETTLE_POLL_S)

    def test_screen_crc_without_the_x_server_is_none(self):
        self.assertIsNone(gd.screen_crc(0.2))

    def test_settle_returns_once_the_screen_is_quiet(self):
        # The screen changes on the first three captures, then holds.
        waited = self.settle_with([b"a", b"b", b"c", b"d"], 0.5)
        self.assertGreaterEqual(waited, gd.SETTLE_QUIET_S)
        self.assertLess(waited, gd.SETTLE_QUIET_S + 4 * gd.SETTLE_POLL_S)

    def test_settle_waits_the_bound_for_a_screen_that_keeps_changing(self):
        waited = self.settle_with([i.to_bytes(2, "big") for i in range(1000)], 0.5)
        self.assertAlmostEqual(waited, 0.5, places=6)

    def test_settle_waits_the_bound_for_a_screen_that_never_changes(self):
        # Nothing drew yet: the fixed wait's whole bound, not the quiet time.
        self.assertAlmostEqual(self.settle_with([b"a"], 0.5), 0.5, places=6)

    def test_settle_catches_a_late_first_draw(self):
        # The program draws 300 ms after the input (15 polls), then holds.
        frames = [b"a"] * 16 + [b"b"]
        waited = self.settle_with(frames, 2.0)
        self.assertGreaterEqual(waited, 0.3 + gd.SETTLE_QUIET_S)
        self.assertLess(waited, 0.3 + gd.SETTLE_QUIET_S + 4 * gd.SETTLE_POLL_S)

    def test_settle_whose_capture_raises_anything_sleeps_the_rest(self):
        import struct
        clock = [0.0]

        def capture():
            raise struct.error("unpack requires a buffer of 24 bytes")

        def sleep(d):
            clock[0] += d

        gd.settle(0.5, capture=capture, now=lambda: clock[0], sleep=sleep)
        self.assertAlmostEqual(clock[0], 0.5, places=6)

    def test_settle_zero_waits_nothing(self):
        self.assertEqual(self.settle_with([b"a"], 0), 0)

    def test_settle_without_the_x_server_sleeps_the_bound(self):
        # setUp's sleep records; there is no X server here.
        gd.settle(0.3)
        self.assertEqual(self.ran, [["sleep", 0.3]])

    def test_settle_whose_capture_fails_sleeps_the_rest(self):
        clock, calls = [0.0], [0]

        def capture():
            calls[0] += 1
            if calls[0] > 2:
                raise RuntimeError("GetImage failed")
            return bytes([calls[0]])

        def sleep(d):
            clock[0] += d

        gd.settle(0.5, capture=capture, now=lambda: clock[0], sleep=sleep)
        self.assertAlmostEqual(clock[0], 0.5, places=6)

    def test_refusals(self):
        for argv in (["act", "--", "start", "--resolution", "800x600"], ["act", "--", "act"],
                     ["act", "--settle-ms", "9000"], ["act", "--screenshot", "rel.jpg"],
                     ["act", "--", "click", "5000", "1"],
                     ["act", "--screenshot", "/tmp/a.jpg", "--print-screenshot", "jpeg"],
                     ["act", "--print-screenshot", "png", "--quality", "50"],
                     ["act", "--print-screenshot", "jpeg", "--quality", "0"],
                     ["act", "--print-screenshot", "gif"]):
            with self.subTest(argv):
                self.assertEqual(gd.main(argv), 2)
        self.assertEqual(self.ran, [])

    def test_print_screenshot_answers_one_json_line(self):
        import json
        out = gd.stdout_of(lambda: self.assertEqual(
            gd.main(["act", "--settle-ms", "250", "--print-screenshot", "jpeg", "--quality", "80", "--", "click", "10", "20"]), 0))
        answer = json.loads(out)
        self.assertEqual(answer, {"output": "", "screenshot": "/9hqcGVn"})
        self.assertEqual(self.ran[0][:4], ["xdotool", "mousemove", "10", "20"])
        self.assertEqual(self.ran[-1][:6], ["import", "-silent", "-window", "root", "-quality", "80"])

    def test_stdout_of_catches_programs_and_python(self):
        import subprocess
        import sys

        def fn():
            print("from python")
            sys.stdout.flush()
            subprocess.run(["echo", "from a program"], check=True)
        self.assertEqual(gd.stdout_of(fn), b"from python\nfrom a program\n")


class LazyModules(unittest.TestCase):
    """Amendment 16 imports some modules when first used. In a fresh Python
    (this test's has them all already), the view server's http.server and
    the script's own code must still reach them as an import would."""

    def test_a_fresh_python_reaches_the_lazy_modules(self):
        import subprocess
        import sys
        code = (
            "import importlib.machinery, importlib.util, sys\n"
            f"loader = importlib.machinery.SourceFileLoader('gd', {os.path.join(HERE, 'gregale-desktop')!r})\n"
            "spec = importlib.util.spec_from_loader('gd', loader)\n"
            "gd = importlib.util.module_from_spec(spec)\n"
            "loader.exec_module(gd)\n"
            "assert 'http.server' not in sys.modules\n"
            "import http.server, urllib.parse\n"
            "assert urllib.parse.urlsplit('http://h/p?q=1').path == '/p'\n"
            "assert gd.urllib.parse.quote('a b') == 'a%20b'\n"
            "assert gd.shutil.which('sh')\n"
            "assert len(gd.hashlib.blake2b(b'x', digest_size=16).digest()) == 16\n"
            "print('ok')\n")
        out = subprocess.run([sys.executable, "-I", "-c", code], capture_output=True, text=True)
        self.assertEqual(out.stdout.strip(), "ok", out.stderr)


LAUNCHER = os.path.join(HERE, "gregale-desktop-launcher")


def load_launcher():
    loader = importlib.machinery.SourceFileLoader("gregale_desktop_launcher", LAUNCHER)
    spec = importlib.util.spec_from_loader("gregale_desktop_launcher", loader)
    module = importlib.util.module_from_spec(spec)
    loader.exec_module(module)
    return module


def read_text(path):
    """path's text, or "" when there is none."""
    try:
        with open(path) as f:
            return f.read()
    except OSError:
        return ""


def fake_command(argv):
    """The server's command in these tests: shows what it was given."""
    import sys
    import time
    if argv[0] == "click":
        with open(os.environ["PID_FILE"], "w") as f:
            f.write(str(os.getpid()))
        time.sleep(30)
    print(json.dumps({"argv": argv, "cwd": os.getcwd(), "env": os.environ.get("PROBE"), "stdin": sys.stdin.read()}))
    print("to stderr", file=sys.stderr)
    return 3


@unittest.skipUnless(hasattr(__import__("socket"), "SO_PEERCRED"), "the action server runs on Linux")
class ActionServer(unittest.TestCase):
    """Amendment 18: the launcher sends a served command to the action
    server, which runs it on the launcher's stdin, stdout and stderr, in its
    directory and environment, and answers its exit code; a launcher that
    dies stops its command; without a server the launcher runs it itself."""

    def setUp(self):
        import signal
        import tempfile
        import time
        self.dir = tempfile.mkdtemp()
        self.sock = os.path.join(self.dir, gd.SERVER_SOCKET)
        self.pid = os.fork()
        if self.pid == 0:
            try:
                gd.cmd_serve(None, path=self.sock, run=fake_command)
            finally:
                os._exit(0)
        deadline = time.monotonic() + 5
        while not os.path.exists(self.sock):
            self.assertLess(time.monotonic(), deadline, "the server did not listen")
            time.sleep(0.01)
        self.addCleanup(lambda: (os.kill(self.pid, signal.SIGKILL), os.waitpid(self.pid, 0)))

    def launch(self, *argv, **kw):
        import subprocess
        import sys
        env = {"XDG_RUNTIME_DIR": self.dir, "PROBE": "p-1", "PID_FILE": os.path.join(self.dir, "pid"), "PATH": os.environ.get("PATH", "")}
        return subprocess.Popen([sys.executable, "-I", LAUNCHER, *argv], env=env, cwd=self.dir, stdin=subprocess.PIPE,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, **kw)

    def test_the_launcher_and_the_server_serve_the_same_commands(self):
        launcher = load_launcher()
        self.assertEqual(launcher.SERVED_COMMANDS, gd.SERVED_COMMANDS)
        self.assertEqual(launcher.SERVER_SOCKET, gd.SERVER_SOCKET)
        for name in gd.SERVED_COMMANDS:
            self.assertIn(name, gd.COMMANDS.keys() | gd.INPUT_COMMANDS)

    def test_a_served_command_runs_as_the_launcher(self):
        p = self.launch("type", "--", "héllo wörld")
        out, err = p.communicate(b"from stdin", timeout=10)
        self.assertEqual(p.returncode, 3, err)
        got = json.loads(out)
        self.assertEqual(got, {"argv": ["type", "--", "héllo wörld"], "cwd": os.path.realpath(self.dir), "env": "p-1",
                               "stdin": "from stdin"})
        self.assertEqual(err, b"to stderr\n")

    def test_a_dead_launcher_stops_its_command(self):
        import signal
        import time
        p = self.launch("click", "1", "2")
        pid_file = os.path.join(self.dir, "pid")
        deadline = time.monotonic() + 5
        while not read_text(pid_file):
            self.assertLess(time.monotonic(), deadline, "the command did not start")
            time.sleep(0.01)
        child = int(read_text(pid_file))
        p.send_signal(signal.SIGKILL)
        p.communicate()
        deadline = time.monotonic() + 5
        while read_text(f"/proc/{child}/stat").split()[2:3] not in ([], ["Z"]):
            self.assertLess(time.monotonic(), deadline, "the command outlived its launcher")
            time.sleep(0.01)
        # The server still serves.
        q = self.launch("size")
        q.communicate(b"", timeout=10)
        self.assertEqual(q.returncode, 3)

    def test_without_a_server_the_launcher_runs_it(self):
        launcher = load_launcher()
        old = os.environ.get("XDG_RUNTIME_DIR")
        os.environ["XDG_RUNTIME_DIR"] = os.path.join(self.dir, "none")
        try:
            self.assertIsNone(launcher.served(["size"]))
        finally:
            if old is None:
                del os.environ["XDG_RUNTIME_DIR"]
            else:
                os.environ["XDG_RUNTIME_DIR"] = old
        # A command the server does not run is never sent.
        self.assertIsNone(launcher.served(["start", "--resolution", "1024x768"]))
        self.assertIsNone(launcher.served([]))

    def test_the_socket_is_the_users_alone(self):
        import stat
        self.assertEqual(stat.S_IMODE(os.stat(self.sock).st_mode) & 0o077, 0)

    def test_requests(self):
        self.assertEqual(gd.decode_request(b"1\0/w\x002\0A=1\0B=x=y\0act\0--\0click"),
                         ("/w", {"A": "1", "B": "x=y"}, ["act", "--", "click"]))
        for bad in (b"", b"2\0/\x000\0size", b"1\0/\x005\0A=1\0size", b"1\0/\0x\0size"):
            with self.assertRaises(ValueError):
                gd.decode_request(bad)

    def test_exit_codes(self):
        import sys

        def raises(e):
            def run():
                raise e
            return run
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(gd.exit_code(lambda: 0), 0)
            self.assertEqual(gd.exit_code(lambda: None), 0)
            self.assertEqual(gd.exit_code(raises(SystemExit(2))), 2)
            self.assertEqual(gd.exit_code(raises(SystemExit("usage"))), 1)
            hook = sys.excepthook
            sys.excepthook = lambda *a: None
            try:
                self.assertEqual(gd.exit_code(raises(KeyError("x"))), 1)
            finally:
                sys.excepthook = hook


class Recording(unittest.TestCase):
    """The recorder's guest contract (ADR-20261124075005 amendment 7): the
    same area layout and commands as gregale-browser's, which vmmd drives."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self.area = self.tmp.name
        self.saved_env = os.environ.get("GREGALE_BROWSER_RECORDING_AREA")
        os.environ["GREGALE_BROWSER_RECORDING_AREA"] = self.area
        self.clock = [1_000_000]
        self.control = [False]

    def tearDown(self):
        if self.saved_env is None:
            os.environ.pop("GREGALE_BROWSER_RECORDING_AREA", None)
        else:
            os.environ["GREGALE_BROWSER_RECORDING_AREA"] = self.saved_env
        self.tmp.cleanup()

    def recorder(self, **flags):
        opts = gd.record_args([x for k, v in flags.items() for x in ("--" + k.replace("_", "-"), str(v))])
        gd.record_on(opts, self.area, self.clock[0])
        return gd.Recorder(self.area, now=lambda: self.clock[0], human_control=lambda: self.control[0])

    def events(self, path=None):
        import json
        with open(path or os.path.join(self.area, "events.jsonl"), encoding="utf-8") as f:
            return [json.loads(line) for line in f]

    def test_record_args_bounds(self):
        self.assertEqual(gd.record_args(["--max-bytes", "0", "--fps", "2", "--segment-sec", "10"])["max_bytes"], 0)
        for bad in (["--fps", "0"], ["--fps", "11"], ["--segment-sec", "61"], ["--first-segment", "0"],
                    ["--nope", "1"], ["--fps"], ["--max-mb", "-1"], ["--max-mb", "1e3"]):
            with self.assertRaises(gd.UsageError, msg=bad):
                gd.record_args(bad)

    def test_record_on_command_line(self):
        # vmmd runs exactly this argv (pkg/vmmdgrpc recordOnArgs).
        argv = ["record-on", "--max-bytes", "104857600", "--fps", "2", "--segment-sec", "10", "--first-segment", "3",
                "--offset-ms", "1000"]
        self.assertEqual(gd.main(argv), 0)
        cfg = gd.recording_config(self.area)
        self.assertEqual((cfg["max_bytes"], cfg["fps"], cfg["segment_ms"]), (104857600, 2, 10_000))
        self.assertEqual(gd.main(["record-on", "--fps", "5"]), 0)
        self.assertEqual(gd.recording_config(self.area)["fps"], 2, "a second record-on keeps the first config")
        self.assertEqual(gd.main(["record-on", "--fps", "99"]), 2)

    def test_record_on_writes_config_once(self):
        first = gd.record_on(gd.record_args(["--max-bytes", "100", "--offset-ms", "5000"]), self.area, 10_000)
        self.assertEqual(first["started_at"], 5_000)
        again = gd.record_on(gd.record_args(["--max-bytes", "999"]), self.area, 20_000)
        self.assertEqual(again, first)
        with self.assertRaises(RuntimeError):
            gd.record_on(gd.record_args([]), os.path.join(self.area, "missing"))

    def test_frames_dedupe_and_fps(self):
        rec = self.recorder(max_bytes=1 << 20, fps=2, segment_sec=10)
        self.assertTrue(rec.frame(b"a", lambda: b"jpeg1"))
        self.clock[0] += 100
        self.assertFalse(rec.frame(b"b", lambda: self.fail("encoded too soon")))
        self.clock[0] += 500
        self.assertFalse(rec.frame(b"a", lambda: self.fail("encoded an unchanged screen")))
        self.assertTrue(rec.frame(b"b", lambda: b"jpeg22"))
        self.assertEqual(sorted(os.listdir(os.path.join(self.area, "current"))), ["0000000000.jpg", "0000000600.jpg"])

    def test_human_control_pauses(self):
        rec = self.recorder(max_bytes=1 << 20)
        self.control[0] = True
        self.assertFalse(rec.frame(b"a", lambda: self.fail("recorded while a person held control")))
        self.assertFalse(rec.frame(b"b", lambda: b"x"))
        self.control[0] = False
        self.clock[0] += 1000
        self.assertTrue(rec.frame(b"c", lambda: b"x"))
        self.assertEqual([e["type"] for e in self.events()], ["paused", "resumed"])
        self.assertEqual(self.events()[0]["reason"], "human_control")

    def test_truncates_at_max_bytes(self):
        rec = self.recorder(max_bytes=10)
        self.assertTrue(rec.frame(b"a", lambda: b"12345678"))
        self.clock[0] += 1000
        self.assertFalse(rec.frame(b"b", lambda: b"123"))
        self.assertTrue(rec.truncated)
        self.assertEqual(self.events()[-1]["type"], "truncated")

    def test_segments_close_take_and_ack(self):
        import contextlib
        import io
        import json
        rec = self.recorder(max_bytes=1 << 20, segment_sec=10)
        rec.frame(b"a", lambda: b"jpeg")
        gd.record_event("window", {"class": "Chromium", "title": "t"}, self.area, self.clock[0] + 50)
        self.clock[0] += 10_000
        rec.tick()
        seg = os.path.join(self.area, "segments", "000001")
        with open(os.path.join(seg, "meta.json"), encoding="utf-8") as f:
            self.assertEqual(json.load(f), {"n": 1, "start_ms": 0, "end_ms": 10_000, "frames": 1, "bytes": 4,
                                            "truncated": False})
        self.assertEqual(self.events(os.path.join(seg, "events.jsonl"))[0]["type"], "window")
        rec.tick()
        self.assertFalse(os.path.exists(os.path.join(self.area, "segments", "000002")))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_recording_take(gd.parse(["recording-take"]))
        take = json.loads(out.getvalue())
        self.assertTrue(take["recording"])
        self.assertEqual([s["n"] for s in take["segments"]], [1])
        self.assertEqual(gd.main(["recording-ack", "1"]), 0)
        self.assertFalse(os.path.exists(seg))
        self.assertEqual(gd.main(["recording-ack", "0"]), 2)

    def test_take_when_off(self):
        import contextlib
        import io
        import json
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(gd.main(["recording-take", "--final"]), 0)
        self.assertEqual(json.loads(out.getvalue()), {"recording": False, "segments": []})

    def test_restart_adopts_open_frames(self):
        rec = self.recorder(max_bytes=1 << 20)
        rec.frame(b"a", lambda: b"jpeg")
        again = gd.Recorder(self.area, now=lambda: self.clock[0], human_control=lambda: False)
        self.assertEqual((again.open_frames, again.open_bytes), (1, 4))

    def test_act_wait_settles_without_a_screenshot(self):
        # A step of several in one call (amendment 23): the screen settles,
        # no image is taken; without --wait a blind act does not wait.
        waited = []
        saved = gd.run, gd.settle, gd.screen_crc, gd.screen_size
        gd.run, gd.screen_size = (lambda argv, capture=False: b""), (lambda: (1024, 768))
        gd.settle = lambda bound, before=None, idle=None, **_: waited.append((bound, before, idle))
        gd.screen_crc = lambda timeout: 7
        try:
            self.assertEqual(gd.main(["act", "--settle-ms", "400", "--wait", "--", "click", "1", "2"]), 0)
            self.assertEqual(gd.main(["act", "--settle-ms", "400", "--", "key", "Return"]), 0)
            self.assertEqual(gd.main(["act", "--settle-ms", "0", "--wait", "--", "key", "Return"]), 0)
        finally:
            gd.run, gd.settle, gd.screen_crc, gd.screen_size = saved
        self.assertEqual(waited, [(0.4, 7, gd.SETTLE_POINTER_IDLE_S["click"])])

    def test_act_records_its_action(self):
        self.recorder(max_bytes=1 << 20)
        saved = gd.run
        gd.run = lambda argv, capture=False: b""
        try:
            aid = "0b9f3c2e-1d4a-4c8b-9e2f-123456789abc"
            self.assertEqual(gd.main(["act", "--action-id", aid, "--", "key", "Return"]), 0)
            self.assertEqual(gd.main(["act", "--action-id", "nope", "--", "key", "Return"]), 2)
        finally:
            gd.run = saved
        ev = self.events()
        self.assertEqual([(e["type"], e.get("kind"), e.get("exit_code")) for e in ev],
                         [("action", "key", None), ("action_end", None, 0)])
        self.assertEqual(ev[0]["action_id"], aid)

    def test_vnc_client_connected(self):
        table = os.path.join(self.area, "tcp")
        header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
        with open(table, "w", encoding="ascii") as f:
            f.write(header + "   0: 0100007F:170C 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000\n")
        self.assertFalse(gd.vnc_client_connected(5900, (table,)))
        with open(table, "a", encoding="ascii") as f:
            f.write("   1: 0100007F:170D 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000\n")
        self.assertFalse(gd.vnc_client_connected(5900, (table,)), "the view-only port does not pause")
        with open(table, "a", encoding="ascii") as f:
            f.write("   2: 0100007F:170C 0100007F:9C41 01 00000000:00000000 00:00000000 00000000  1000\n")
        self.assertTrue(gd.vnc_client_connected(5900, (table,)))

    def test_focused_window(self):
        saved = gd.subprocess.run, gd.run
        calls = []

        class Out:
            returncode, stdout = 0, b"73400323\n"

        gd.subprocess.run = lambda argv, **kw: (calls.append(argv), Out())[1]
        gd.run = lambda argv, capture=False: (b"0x04600003  0 mousepad.Mousepad  host  notes - Mousepad\n"
                                              b"0x01e00004 -1 xfce4-panel.Xfce4-panel  host  xfce4-panel\n")
        try:
            self.assertEqual(gd.focused_window(), ("mousepad.Mousepad", "notes - Mousepad"))
            Out.stdout = b"12\n"
            self.assertIsNone(gd.focused_window())
        finally:
            gd.subprocess.run, gd.run = saved
        self.assertEqual(calls[0], ["xdotool", "getactivewindow"])

    def test_recorder_is_supervised(self):
        procs = dict(gd.desktop_processes())
        self.assertEqual(procs["recorder"][-1], "record-loop")


class Profile(unittest.TestCase):
    """Desktop profiles (ADR-20261124075005 amendment 10)."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.home = os.path.join(self.tmp.name, "home")
        self.area = os.path.join(self.tmp.name, "area")
        os.makedirs(self.area)
        saved = (gd.RELOAD_REQUEST, gd.RELOAD_DONE, gd.HANDBACK_MARKER)
        gd.RELOAD_REQUEST = os.path.join(self.tmp.name, "reload.json")
        gd.RELOAD_DONE = os.path.join(self.tmp.name, "reloaded.json")
        gd.HANDBACK_MARKER = os.path.join(self.tmp.name, "logs", "handback")
        self.addCleanup(lambda: setattr(gd, "RELOAD_REQUEST", saved[0]) or setattr(gd, "RELOAD_DONE", saved[1])
                        or setattr(gd, "HANDBACK_MARKER", saved[2]))

    def write(self, rel, data=b"x"):
        path = os.path.join(self.home, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(data)

    def files(self, root):
        out = []
        for d, _dirs, names in os.walk(root):
            out += [os.path.relpath(os.path.join(d, n), root) for n in names]
        return sorted(out)

    def test_save_keeps_home_without_caches_and_links(self):
        self.write("Desktop/notes.txt", b"hello")
        self.write(".config/chromium/Default/Cookies", b"c" * 10)
        self.write(".config/chromium/Default/Cache/data_0")
        self.write(".config/chromium/SingletonLock")
        self.write(".cache/fontconfig/x")
        self.write(".local/share/Trash/files/old")
        self.write(".xsession-errors")
        self.write("Documents/Cache/kept")
        os.symlink("/etc/passwd", os.path.join(self.home, "link"))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_profile_save(None, area=self.area, home=self.home)
        save = os.path.join(self.area, "save")
        self.assertEqual(self.files(save), [".config/chromium/Default/Cookies", "Desktop/notes.txt", "Documents/Cache/kept"])
        counts = json.loads(out.getvalue())
        self.assertEqual(counts["bytes"], 5 + 10 + 1)
        self.assertEqual(counts["files"], 3)
        # Files plus .config, .config/chromium, Default, Desktop, Documents,
        # Documents/Cache, and .local and .local/share (Trash left out).
        self.assertEqual(counts["entries"], 3 + 8)
        gd.cmd_profile_save_clear(None, area=self.area)
        self.assertFalse(os.path.exists(save))

    def test_put_profile_replaces_home(self):
        self.write("old.txt")
        load = os.path.join(self.area, "load")
        os.makedirs(os.path.join(load, "Desktop"))
        with open(os.path.join(load, "Desktop", "kept.txt"), "w") as f:
            f.write("k")
        gd.put_profile(load, self.home)
        self.assertEqual(self.files(self.home), ["Desktop/kept.txt"])
        self.assertFalse(os.path.exists(load))

    def test_stop_keeps_the_desktop_helpers(self):
        class P:
            def __init__(self, pid):
                self.pid = pid

            def poll(self):
                return None

        procs = {"xfce": [[], P(20), 0.0], "x11vnc": [[], P(30), 0.0], "novnc": [[], P(40), 0.0]}
        # 10 Xvfb; 20 xfce with 21 panel; 30 x11vnc; 40 novnc with 41 its
        # worker; 50 an app started from the panel; 60 profile-load.
        alive = {10: 1, 20: 5, 21: 20, 30: 5, 40: 5, 41: 40, 50: 1, 60: 1}
        killed = []

        def kill(pid, sig):
            killed.append((pid, sig))
            alive.pop(pid, None)

        gd.stop_session_programs(procs, 10, 60, own=lambda: sorted(alive), parents=lambda: dict(alive), kill=kill, grace=0.2)
        self.assertEqual(sorted(p for p, _ in killed), [20, 21, 50])
        self.assertEqual(sorted(alive), [10, 30, 40, 41, 60])

    def test_reload_session_puts_the_profile_and_restarts_xfce(self):
        self.write("old.txt")
        load = os.path.join(self.area, "load")
        os.makedirs(load)
        with open(os.path.join(load, "new.txt"), "w") as f:
            f.write("n")
        gd.write_json_atomic(gd.RELOAD_REQUEST, {"pid": 60})

        class P:
            pid, terminated = 20, False

            def poll(self):
                return None

            def terminate(self):
                P.terminated = True

        procs = {"xfce": [["xfce-argv"], P(), 0.0]}
        stopped, spawned = [], []
        gd.reload_session(procs, 10, area=self.area, home=self.home, stop=lambda p, x, loader: stopped.append((x, loader)),
                          spawner=lambda name, argv: (spawned.append((name, argv)), "new-xfce")[1])
        self.assertEqual(stopped, [(10, 60)])
        self.assertTrue(P.terminated)
        self.assertEqual(spawned, [("xfce", ["xfce-argv"])])
        self.assertEqual(procs["xfce"][1], "new-xfce")
        self.assertEqual(self.files(self.home), ["new.txt"])
        self.assertEqual(gd.read_json(gd.RELOAD_DONE, {}), {"ok": True})
        self.assertFalse(os.path.exists(gd.RELOAD_REQUEST))

    def test_handback_marks_a_client_leaving(self):
        states = [False, True, True, False, False]
        clock = [0.0]

        def now():
            clock[0] += 1.0
            return clock[0]

        w = gd.HandbackWatch(connected=lambda: states.pop(0), now=now)
        for _ in range(3):
            w.check()
        self.assertFalse(os.path.exists(gd.HANDBACK_MARKER))
        w.check()
        self.assertTrue(os.path.exists(gd.HANDBACK_MARKER))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_profile_handback(None)
            gd.cmd_profile_handback(None)
        self.assertEqual(out.getvalue().split(), ['{"handback":true}', '{"handback":false}'])

    def test_profile_commands_parse(self):
        for name in ("profile-save", "profile-save-clear", "profile-load", "profile-handback"):
            self.assertIn(gd.parse([name]).cmd, gd.COMMANDS)


def tsv(*words):
    """Tesseract TSV of word rows: (text, left, top, width, height, conf) in
    the OCR_SCALE-times screen."""
    head = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext"
    rows = [f"5\t1\t1\t1\t1\t{i}\t{l}\t{t}\t{w}\t{h}\t{c}\t{text}" for i, (text, l, t, w, h, c) in enumerate(words, 1)]
    return "\n".join([head, "1\t1\t0\t0\t0\t0\t0\t0\t2560\t1600\t-1\t"] + rows)


# A menu bar and a dialog, at twice the screen's size as Tesseract reads it.
SCREEN_TSV = tsv(("File", 20, 10, 60, 30, 95), ("Edit", 120, 10, 60, 30, 94),
                 ("Save", 400, 600, 80, 30, 92), ("Save", 600, 600, 80, 30, 91), ("as...", 690, 600, 70, 30, 90),
                 ("Cancel", 800, 600, 120, 30, 96), ("noise", 1000, 1000, 50, 30, 12))


class FindText(unittest.TestCase):
    """Text on the screen (ADR-20261124075005 amendment 25)."""

    def words(self):
        return gd.ocr_words(ocr=SCREEN_TSV)

    def test_words_are_in_screen_pixels(self):
        words = self.words()
        self.assertEqual([w["text"] for w in words], ["File", "Edit", "Save", "Save", "as...", "Cancel", "noise"])
        self.assertEqual((words[0]["x"], words[0]["y"], words[0]["width"], words[0]["height"]), (10, 5, 30, 15))

    def test_low_confidence_words_only_when_nothing_else_matches(self):
        # "noise" (confidence 12) is found only because nothing confident is.
        self.assertEqual([m["confidence"] for m in gd.find_text("noise", self.words())], [12])
        # A confident match keeps low-confidence ones out.
        words = gd.ocr_words(ocr=tsv(("Open", 100, 100, 80, 30, 95), ("Open", 900, 900, 80, 30, 5)))
        self.assertEqual(len(gd.find_text("open", words)), 1)

    def test_button_borders_split_phrases(self):
        # Chromium buttons as Tesseract reads them: borders become "||" words.
        row = gd.ocr_words(ocr=tsv(("Save", 142, 584, 70, 24, 96), ("draft", 223, 584, 63, 24, 96), ("||", 300, 576, 12, 44, 82),
                                   ("Cancel", 328, 584, 97, 24, 96), ("||", 440, 580, 14, 36, 90),
                                   ("Submit", 469, 584, 98, 24, 96), ("order", 577, 584, 73, 24, 95), ("|", 664, 580, 2, 36, 96)))
        self.assertEqual([" ".join(w["text"] for w in p) for p in gd.text_phrases(row)], ["Save draft", "Cancel", "Submit order"])
        self.assertTrue(gd.find_text("Cancel", row)[0]["exact"])
        self.assertTrue(gd.find_text("submit order", row)[0]["exact"])
        # The same row read live, a border as "|}" (2026-12-09 on the test host).
        live = gd.ocr_words(ocr=tsv(("|", 124, 580, 2, 36, 96), ("Save", 142, 584, 70, 24, 96), ("draft", 223, 584, 63, 24, 96),
                                    ("|}", 300, 580, 12, 36, 71), ("Cancel", 328, 584, 97, 24, 96), ("||", 440, 580, 14, 36, 78),
                                    ("Submit", 469, 584, 98, 24, 96), ("order", 577, 584, 73, 24, 96), ("|", 664, 580, 2, 36, 96)))
        for q in ("Save draft", "Cancel", "Submit order"):
            self.assertTrue(gd.find_text(q, live)[0]["exact"], q)

    def test_confusable_letters_match(self):
        # Thunar's "invoice-2026-11.xlsx" as Tesseract read it, at confidence 0.
        words = gd.ocr_words(ocr=tsv(("invoice-2026-11.xIsx", 366, 406, 249, 20, 0), ("notes.txt", 706, 409, 109, 17, 91)))
        found = gd.find_text("invoice-2026-11.xlsx", words)
        self.assertEqual([(m["text"], m["exact"], m["confidence"]) for m in found], [("invoice-2026-11.xIsx", True, 0)])
        self.assertEqual(gd.find_text("2O26", words)[0]["text"], "invoice-2026-11.xIsx")

    def test_symbols_stay_in_a_phrase(self):
        # Only border characters split phrases: "&" and "..." are words of the label.
        row = gd.ocr_words(ocr=tsv(("Save", 100, 100, 70, 24, 95), ("&", 180, 100, 14, 24, 90), ("close", 204, 100, 70, 24, 95),
                                   ("Save", 600, 100, 70, 24, 95), ("as", 680, 100, 30, 24, 95), ("...", 720, 100, 20, 24, 80)))
        self.assertTrue(gd.find_text("Save & close", row)[0]["exact"])
        self.assertTrue(gd.find_text("save as ...", row)[0]["exact"])

    def test_a_border_glued_to_a_word_is_not_part_of_it(self):
        words = gd.ocr_words(ocr=tsv(("|Save", 100, 100, 80, 30, 92)))
        found = gd.find_text("Save", words)
        self.assertEqual([(m["text"], m["exact"]) for m in found], [("|Save", True)])
        self.assertTrue(gd.whole_words("|Save", "Save"))
        self.assertTrue(gd.whole_words("Save|", "save"))
        self.assertFalse(gd.whole_words("lSave", "Save"))

    def test_a_faint_exact_match_beats_a_confident_partial_one(self):
        words = gd.ocr_words(ocr=tsv(("Tokens", 100, 100, 120, 30, 95), ("OK", 900, 900, 40, 30, 20)))
        found = gd.find_text("OK", words)
        self.assertEqual([(m["text"], m["exact"], m["confidence"]) for m in found][0], ("OK", True, 20))

    def test_click_refuses_a_faint_match(self):
        words = gd.ocr_words(ocr=tsv(("0K", 900, 900, 40, 30, 3)))
        clicks = []
        with self.assertRaisesRegex(RuntimeError, r"'OK' was read only faintly \(confidence 3\) at \(460, 457\)"):
            gd.cmd_click_text(gd.parse(["click-text", "--", "OK"]), words=words, xdo=clicks.append)
        self.assertEqual(clicks, [])
        # find-text still answers it, with its confidence.
        self.assertEqual(gd.find_text("OK", words)[0]["confidence"], 3)

    def test_the_letter_read_as_asked_wins_over_a_look_alike(self):
        words = gd.ocr_words(ocr=tsv(("1", 100, 100, 20, 30, 90), ("i", 300, 100, 20, 30, 90)))
        found = gd.find_text("1", words)
        self.assertEqual([m["text"] for m in found], ["1", "i"])
        self.assertEqual(gd.click_target("1", found)["text"], "1")
        self.assertEqual(gd.click_target("i", gd.find_text("i", words))["text"], "i")

    def test_phrases_split_on_gaps(self):
        texts = [" ".join(w["text"] for w in p) for p in gd.text_phrases(self.words())]
        self.assertIn("Save as...", texts)
        self.assertIn("Save", texts)
        self.assertIn("Cancel", texts)

    def test_matches_exact_first(self):
        found = gd.find_text("save", self.words())
        self.assertEqual([(m["text"], m["exact"]) for m in found], [("Save", True), ("Save", False)])
        first = found[0]
        self.assertEqual((first["center_x"], first["center_y"]), (220, 307))

    def test_a_phrase_matches_across_words(self):
        found = gd.find_text("Save  AS…", self.words())
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0]["text"], "Save as...")
        self.assertTrue(found[0]["exact"])
        self.assertEqual((found[0]["x"], found[0]["width"]), (300, 80))

    def test_click_takes_the_one_exact_match(self):
        clicks = []
        out = io.StringIO()
        args = gd.parse(["click-text", "--double", "--", "Cancel"])
        with contextlib.redirect_stdout(out):
            gd.cmd_click_text(args, words=self.words(), xdo=clicks.append)
        self.assertEqual(clicks[0][:4], ["xdotool", "mousemove", "430", "307"])
        self.assertEqual(clicks[0].count("mousedown"), 2)
        self.assertEqual(json.loads(out.getvalue())["clicked"]["text"], "Cancel")

    def test_click_refuses_none_or_several(self):
        two = gd.ocr_words(ocr=tsv(("OK", 100, 100, 40, 30, 90), ("OK", 900, 900, 40, 30, 90)))
        with self.assertRaisesRegex(RuntimeError, r"'OK' is on the screen 2 times: 'OK' at \(60, 57\); 'OK' at \(460, 457\)"):
            gd.cmd_click_text(gd.parse(["click-text", "--", "OK"]), words=two, xdo=lambda argv: None)
        with self.assertRaisesRegex(RuntimeError, "no text 'Apply' on the screen"):
            gd.cmd_click_text(gd.parse(["click-text", "--", "Apply"]), words=two, xdo=lambda argv: None)

    def test_click_refuses_text_only_inside_words(self):
        # "Save" is only inside "Unsaved": no guess clicks that label.
        inside = gd.ocr_words(ocr=tsv(("Unsaved", 100, 100, 140, 30, 90), ("changes", 260, 100, 140, 30, 90)))
        with self.assertRaisesRegex(RuntimeError, r"'Save' is on the screen only inside other words: 'Unsaved' at \(85, 57\)"):
            gd.cmd_click_text(gd.parse(["click-text", "--", "Save"]), words=inside, xdo=lambda argv: None)
        # A whole word inside a longer label is clicked, its punctuation aside.
        label = gd.ocr_words(ocr=tsv(("Save:", 100, 100, 90, 30, 90), ("draft", 200, 100, 90, 30, 90)))
        self.assertEqual(gd.click_target("save", gd.find_text("save", label))["text"], "Save:")

    def test_ocr_timeout_is_one_line(self):
        def slow(argv, **kw):
            raise gd.subprocess.TimeoutExpired(argv, kw["timeout"])
        with self.assertRaisesRegex(RuntimeError, r"^reading the screen's text took over \d+ s$"):
            gd.ocr_tsv(b"P6 1 1 255\n\0\0\0", "ppm", run_ocr=slow)

    def test_find_prints_matches(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_find_text(gd.parse(["find-text", "--", "Edit"]), words=self.words())
        got = json.loads(out.getvalue())
        self.assertEqual(got["query"], "Edit")
        self.assertEqual([m["text"] for m in got["matches"]], ["Edit"])

    def test_query_is_checked(self):
        for argv in (["find-text"], ["find-text", "--", "a\tb"], ["find-text", "--", "x" * 201]):
            with self.assertRaises(gd.UsageError):
                gd.query_text(gd.parse(argv).text)

    def test_act_runs_them(self):
        self.assertIn("find-text", gd.ACT_COMMANDS)
        self.assertIn("click-text", gd.SERVED_COMMANDS)


class ChooseFile(unittest.TestCase):
    """choose-file (ADR-20261124075005 amendment 26)."""

    def setUp(self):
        import tempfile
        self.tmp = tempfile.TemporaryDirectory()
        self.home = self.tmp.name
        os.makedirs(os.path.join(self.home, "Documents", "receipts"))
        for name in ("receipt-1123.pdf", "receipt-1132.pdf"):
            with open(os.path.join(self.home, "Documents", "receipts", name), "w") as f:
                f.write("x")
        self.old_home = os.environ.get("HOME")
        os.environ["HOME"] = self.home

    def tearDown(self):
        if self.old_home is None:
            os.environ.pop("HOME", None)
        else:
            os.environ["HOME"] = self.old_home
        self.tmp.cleanup()

    def test_paths(self):
        want = os.path.join(self.home, "Documents", "receipts", "receipt-1123.pdf")
        for arg in ("~/Documents/receipts/receipt-1123.pdf", "Documents/receipts/receipt-1123.pdf", want,
                    "~/Documents/../Documents/receipts/receipt-1123.pdf"):
            with self.subTest(arg=arg):
                self.assertEqual(gd.choose_file_path(arg), want)
        self.assertEqual(gd.choose_file_path("~"), self.home)

    def test_missing_path_names_home_and_the_nearest_folder(self):
        with self.assertRaises(gd.UsageError) as e:
            gd.choose_file_path("/app/Documents/receipts/receipt-1123.pdf")
        self.assertIn("home is " + self.home, str(e.exception))
        with self.assertRaises(gd.UsageError) as e:
            gd.choose_file_path("~/Documents/receipts/2026/receipt.pdf")
        self.assertIn("receipts holds: receipt-1123.pdf, receipt-1132.pdf", str(e.exception))
        for bad in ("", "a\nb", "x" * 5000):
            with self.assertRaises(gd.UsageError):
                gd.choose_file_path(bad)

    def test_dialog_titles(self):
        for title in ("Open File", "Open Files", "Save File", "File Upload", "Select Folder", "Open", "Choose an image to upload",
                      "Insert Image", "Save As"):
            with self.subTest(title=title):
                self.assertTrue(gd.FILE_DIALOG_RE.search(title))
        for title in ("Expenses - Chromium", "Opening hours", "Terminal", "Save the whales - Chromium"):
            with self.subTest(title=title):
                self.assertFalse(gd.FILE_DIALOG_RE.search(title))

    def run_choose(self, path, windows, gone_after=1):
        calls, looks, clock = [], [0], [0.0]

        def lines():
            looks[0] += 1
            return windows if looks[0] <= gone_after else windows[:-1]

        def sleep(d):
            clock[0] += d

        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_choose_file(gd.parse(["choose-file", "--", path]), lines=lines, active=lambda: "9", xdo=calls.append,
                               now=lambda: clock[0], sleep=sleep)
        return calls, json.loads(out.getvalue())

    def test_types_the_path_into_the_dialog(self):
        windows = ["7\tchromium.Chromium\tExpenses - Chromium", "9\tchromium.Chromium\tOpen File"]
        calls, got = self.run_choose("~/Documents/receipts/receipt-1123.pdf", windows, gone_after=2)
        path = os.path.join(self.home, "Documents", "receipts", "receipt-1123.pdf")
        self.assertEqual(calls, [["xdotool", "windowactivate", "--sync", "9"], ["xdotool", "key", "--clearmodifiers", "ctrl+l", "ctrl+a"],
                                 gd.type_argv(path), ["xdotool", "key", "--clearmodifiers", "Delete"],
                                 ["xdotool", "key", "--clearmodifiers", "Tab"], ["xdotool", "key", "--clearmodifiers", "alt+o"]])
        self.assertEqual(got, {"chose": path, "dialog": "Open File", "closed": True})

    def test_save_dialog_presses_save(self):
        calls, _ = self.run_choose("~/Documents/receipts/receipt-1123.pdf", ["9\tmousepad.Mousepad\tSave As"], gone_after=2)
        self.assertEqual(calls[-1], ["xdotool", "key", "--clearmodifiers", "alt+s"])

    def test_dialog_still_open(self):
        windows = ["9\tchromium.Chromium\tOpen File"]
        _, got = self.run_choose("~/Documents/receipts/receipt-1123.pdf", windows, gone_after=10**6)
        self.assertFalse(got["closed"])
        self.assertIn("still open", got["note"])

    def test_folder_is_refused_with_its_names(self):
        with self.assertRaises(gd.UsageError) as e:
            self.run_choose("~/Documents/receipts", ["9\tchromium.Chromium\tOpen File"])
        self.assertIn("is a folder", str(e.exception))
        self.assertIn("holds: receipt-1123.pdf, receipt-1132.pdf", str(e.exception))

    def test_folder_dialog_takes_a_folder(self):
        calls, got = self.run_choose("~/Documents", ["9\tchromium.Chromium\tSelect Folder"], gone_after=2)
        self.assertTrue(got["closed"])
        self.assertEqual(calls[-1], ["xdotool", "key", "--clearmodifiers", "alt+o"])

    def test_no_dialog(self):
        with self.assertRaises(RuntimeError) as e:
            gd.cmd_choose_file(gd.parse(["choose-file", "--", "~"]), lines=lambda: ["7\tchromium.Chromium\tExpenses"],
                               active=lambda: "7", xdo=lambda a: None)
        self.assertIn("no file dialog is open", str(e.exception))

    def test_one_path(self):
        with self.assertRaises(gd.UsageError):
            gd.cmd_choose_file(gd.parse(["choose-file", "--", "a", "b"]), lines=lambda: [], active=lambda: "", xdo=lambda a: None)

    def test_act_and_server_run_it(self):
        self.assertIn("choose-file", gd.ACT_COMMANDS)
        self.assertIn("choose-file", gd.SERVED_COMMANDS)

    def test_launch_names_home(self):
        real = gd.wait_new_window
        gd.wait_new_window = lambda before, app: "2\tmousepad.Mousepad\tUntitled"
        try:
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                gd.launched({}, "mousepad", "mousepad")
        finally:
            gd.wait_new_window = real
        self.assertEqual(out.getvalue(), f"2\tmousepad.Mousepad\tUntitled\nhome: {self.home}\n")


if __name__ == "__main__":
    unittest.main()


class HelpAndSecrets(unittest.TestCase):
    """request-help, the hold while a person is in the live view, and
    type-secret's checks (ADR-20261124075005 amendment 27)."""

    def setUp(self):
        self.dir = __import__("tempfile").mkdtemp()
        self.marker = os.path.join(self.dir, "help.json")

    def test_help_holds_only_while_a_person_is_connected(self):
        self.assertFalse(gd.help_held(self.marker, connected=lambda: True))
        out = io.StringIO()
        with contextlib.redirect_stdout(out), unittest.mock.patch.object(gd, "atspi", side_effect=RuntimeError("no bus")):
            gd.cmd_request_help(None, marker=self.marker, connected=lambda: False, now=lambda: 1000.0)
        self.assertEqual(json.loads(out.getvalue()), {"asked": True, "origin": "", "controlled": False})
        self.assertFalse(gd.help_held(self.marker, connected=lambda: False, now=lambda: 1001.0))
        self.assertTrue(gd.help_held(self.marker, connected=lambda: True, now=lambda: 1001.0))
        self.assertFalse(gd.help_held(self.marker, connected=lambda: True, now=lambda: 1000.0 + gd.HELP_HOLD_S + 1))
        self.assertFalse(os.path.exists(self.marker), "a request nobody answered expires")

    def test_held_commands_are_refused_with_exit_75(self):
        err = io.StringIO()
        with unittest.mock.patch.object(gd, "help_held", return_value=True), contextlib.redirect_stderr(err):
            self.assertEqual(gd.main(["click", "10", "20"]), gd.HELD_EXIT)
            self.assertEqual(gd.main(["type-secret", "--name", "a", "--site", "a.example.com"]), gd.HELD_EXIT)
        self.assertIn("a person is using this desktop", err.getvalue())
        self.assertTrue({"screenshot", "windows", "tree", "find-text", "request-help"}.isdisjoint(gd.HELD_COMMANDS))
        self.assertIn("type-secret", gd.ACT_COMMANDS)
        self.assertIn("request-help", gd.ACT_COMMANDS)

    def test_handback_ends_the_help_request(self):
        with open(self.marker, "w", encoding="ascii") as f:
            f.write('{"since": 1}')
        states, clock = [True, False], [0.0]

        def now():
            clock[0] += 2.0
            return clock[0]

        w = gd.HandbackWatch(connected=lambda: states.pop(0), now=now, marker=os.path.join(self.dir, "handback"),
                             help_marker=self.marker)
        w.check()
        self.assertTrue(os.path.exists(self.marker))
        w.check()
        self.assertFalse(os.path.exists(self.marker))

    def help_status(self, now, connected=False):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            gd.cmd_help_status(None, marker=self.marker, connected=lambda: connected, now=lambda: now)
        return json.loads(out.getvalue())

    def test_help_status_reports_how_the_request_ended(self):
        # ADR-20261215080439 §5: a computer-use run polls help-status.
        self.assertEqual(self.help_status(5.0), {"pending": False, "controlled": False, "ended": "expired"})
        with contextlib.redirect_stdout(io.StringIO()), unittest.mock.patch.object(gd, "atspi", side_effect=RuntimeError("no bus")):
            gd.cmd_request_help(None, marker=self.marker, connected=lambda: False, now=lambda: 1000.0)
        self.assertEqual(self.help_status(1001.0, connected=True), {"pending": True, "controlled": True})
        self.assertEqual(self.help_status(1000.0 + gd.HELP_HOLD_S + 1)["ended"], "expired")
        states, clock = [True, False], [0.0]

        def now():
            clock[0] += 2.0
            return clock[0]

        w = gd.HandbackWatch(connected=lambda: states.pop(0), now=now, marker=os.path.join(self.dir, "handback"),
                             help_marker=self.marker)
        w.check()
        w.check()
        self.assertEqual(self.help_status(1002.0), {"pending": False, "controlled": False, "ended": "handed_back"})
        with contextlib.redirect_stdout(io.StringIO()), unittest.mock.patch.object(gd, "atspi", side_effect=RuntimeError("no bus")):
            gd.cmd_request_help(None, marker=self.marker, connected=lambda: False, now=lambda: 2000.0)
        self.assertTrue(self.help_status(2001.0)["pending"], "a new request clears the last hand-back")

    def test_sites_and_pages(self):
        sites = ["login.acme.com", "*.auth.acme.com"]
        self.assertTrue(gd.site_matches("login.acme.com", sites))
        self.assertTrue(gd.site_matches("eu.auth.acme.com", sites))
        self.assertFalse(gd.site_matches("auth.acme.com", sites))
        self.assertFalse(gd.site_matches("login.acme.com.evil.example", sites))
        self.assertEqual(gd.secret_target_problem(["https://login.acme.com/signin?x=1"], sites), "")
        cases = {
            "not https": ["http://login.acme.com/"],
            "not one of the credential's sites": ["https://evil.example/"],
            "on no page": [],
        }
        for want, urls in cases.items():
            self.assertIn(want, gd.secret_target_problem(urls, sites))
        # A login frame inside another site's page: every page must match.
        self.assertIn("evil.example", gd.secret_target_problem(["https://login.acme.com/", "https://evil.example/"], sites))
        self.assertEqual(gd.secret_target_problem(["http://login.acme.com/"], sites, allow_http=True), "")

    def test_type_secret_types_only_into_a_field_on_a_site(self):
        field = unittest.mock.Mock()
        field.role.return_value = "password text"
        typed = []
        args = gd.parse(["type-secret", "--name", "acme", "--site", "login.acme.com"])
        stdin = io.BytesIO(b"hunter2!")
        with unittest.mock.patch.object(gd, "chromium_app", return_value=object()), \
                unittest.mock.patch.object(gd, "walk_focused", return_value=field), \
                unittest.mock.patch.object(gd, "safe_states", return_value={"editable", "focused"}), \
                unittest.mock.patch.object(gd, "page_urls", return_value=["https://login.acme.com/"]), \
                unittest.mock.patch.object(gd, "TYPING_MARKER", os.path.join(self.dir, "typing")):
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                gd.cmd_type_secret(args, stdin=io.TextIOWrapper(stdin), at=object(), typer=typed.append)
            self.assertEqual(typed, [b"hunter2!"])
            self.assertEqual(json.loads(out.getvalue()), {"typed": True, "name": "acme", "site": "login.acme.com", "field": "password"})
            self.assertNotIn("hunter2", out.getvalue())
            with unittest.mock.patch.object(gd, "page_urls", return_value=["https://evil.example/"]):
                with self.assertRaises(RuntimeError) as e:
                    gd.cmd_type_secret(args, stdin=io.TextIOWrapper(io.BytesIO(b"hunter2!")), at=object(), typer=typed.append)
            self.assertIn("evil.example", str(e.exception))
            self.assertNotIn("hunter2", str(e.exception))
            field.role.return_value = "push button"
            with self.assertRaises(RuntimeError) as e:
                gd.cmd_type_secret(args, stdin=io.TextIOWrapper(io.BytesIO(b"hunter2!")), at=object(), typer=typed.append)
            self.assertIn("not a text or password field", str(e.exception))
        self.assertEqual(len(typed), 1)
        self.assertFalse(os.path.exists(os.path.join(self.dir, "typing")))

    def test_secret_input_bounds(self):
        for bad in (b"", b"tab\there", b"x" * (gd.SECRET_MAX_BYTES + 1)):
            with self.assertRaises(gd.UsageError):
                gd.read_secret(io.TextIOWrapper(io.BytesIO(bad)))
        self.assertEqual(gd.read_secret(io.TextIOWrapper(io.BytesIO(b"ok"))), b"ok")

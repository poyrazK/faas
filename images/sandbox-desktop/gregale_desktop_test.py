"""Unit tests for gregale-desktop's argument checks (ADR-20261124075005 §4).

They need no X server: they check the xdotool argv each input command
builds and the input each command refuses. The image smoke test runs the
real desktop.
"""

import importlib.machinery
import importlib.util
import os
import struct
import unittest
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
            ("move", "0", "767"): ["xdotool", "mousemove", "0", "767"],
            ("down", "--button", "middle"): ["xdotool", "mousedown", "2"],
            ("up",): ["xdotool", "mouseup", "1"],
            ("drag", "1", "2", "3", "4"): ["xdotool", "mousemove", "1", "2", "mousedown", "1", "sleep", "0.1",
                                           "mousemove", "3", "4", "sleep", "0.1", "mouseup", "1"],
            ("scroll", "down"): ["xdotool", "mousedown", "5", "sleep", "0.02", "mouseup", "5"],
            ("scroll", "left", "2"): ["xdotool", "mousedown", "6", "sleep", "0.02", "mouseup", "6",
                                      "sleep", "0.03", "mousedown", "6", "sleep", "0.02", "mouseup", "6"],
            ("type", "--", "-rf /; $(reboot)"): ["xdotool", "type", "--clearmodifiers", "--delay", "8", "--", "-rf /; $(reboot)"],
            ("key", "enter", "ctrl+c", "ctrl+shift+T", "+"):
                ["xdotool", "key", "--clearmodifiers", "--", "Return", "ctrl+c", "ctrl+shift+T", "plus"],
        }
        for cli, want in cases.items():
            with self.subTest(cli=cli):
                self.assertEqual(argv_for(*cli), want)

    def test_refused(self):
        refused = [
            ("click", "1024", "0"),
            ("click", "-1", "0"),
            ("click", "1.5", "2"),
            ("move", "0", "768"),
            ("drag", "0", "0", "2000", "0"),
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

    def test_launch_args_after_dashes(self):
        args = gd.parse(["launch", "chromium", "--", "--incognito", "https://example.com"])
        self.assertEqual(args.args, ["--incognito", "https://example.com"])


class Processes(unittest.TestCase):
    def test_vnc_is_loopback_and_view_only_takes_no_input(self):
        procs = dict(gd.desktop_processes())
        self.assertIn("-localhost", procs["x11vnc"])
        self.assertNotIn("-viewonly", procs["x11vnc"])
        self.assertIn("-viewonly", procs["x11vnc-viewonly"])
        self.assertEqual(procs["novnc"][-2:], ["127.0.0.1:6080", "127.0.0.1:5900"])
        self.assertEqual(procs["novnc-viewonly"][-2:], ["127.0.0.1:6081", "127.0.0.1:5901"])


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
        self.saved = (gd.run, gd.screen_size, gd.time.sleep)
        gd.run = lambda argv, capture=False: (self.ran.append(argv), b"\xff\xd8jpeg" if capture else None)[1]
        gd.screen_size = lambda: (1024, 768)
        gd.time.sleep = lambda s: self.ran.append(["sleep", s])

    def tearDown(self):
        gd.run, gd.screen_size, gd.time.sleep = self.saved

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

    def test_refusals(self):
        for argv in (["act", "--", "start", "--resolution", "800x600"], ["act", "--", "act"],
                     ["act", "--settle-ms", "9000"], ["act", "--screenshot", "rel.jpg"],
                     ["act", "--", "click", "5000", "1"]):
            with self.subTest(argv):
                self.assertEqual(gd.main(argv), 2)
        self.assertEqual(self.ran, [])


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


if __name__ == "__main__":
    unittest.main()

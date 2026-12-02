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


if __name__ == "__main__":
    unittest.main()

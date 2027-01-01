# adr: 20261218140941 — sandbox workspace sync in the SDK: the Python port of
# pkg/wsync replays the Go vectors (ignore grammar, versions, plans, scans,
# apply streams), its push stream is read by Go, and Sandbox.sync runs a
# two-way sync against a fake data plane, stopping on conflicts.

from __future__ import annotations

import asyncio
import base64
import datetime
import gzip
import hashlib
import io
import json
import os
import queue
import random
import shutil
import stat
import subprocess
import tarfile
import tempfile
import time
import unittest
from typing import Any, Callable, Dict, List, Optional, Set, Tuple
from unittest import mock
from urllib.parse import parse_qs, urlsplit

from gregale_sandbox_e2b import AsyncSandbox, Sandbox, SandboxException, SyncConflictException, SyncSelected, kept_syncs, undo_sync
from gregale_sandbox_e2b import chunks as ch
from gregale_sandbox_e2b import sync as sync_module
from gregale_sandbox_e2b import syncdirs as sd
from gregale_sandbox_e2b import wsync as w
from gregale_sandbox_e2b.api import clock_offset
from gregale_sandbox_e2b.synckeep import Bases, HashFile
from gregale_sandbox_e2b.textmerge import merge_text

HERE = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(HERE, "wsync_vectors.json"), encoding="utf-8") as _f:
    V = json.load(_f)


def op_json(op: w.Op) -> Dict[str, Any]:
    out: Dict[str, Any] = {"kind": op.kind, "path": op.path, "base": op.base}
    if op.kind == "put":
        out["version"] = w.version(op.entry)
    return out


def stream_op_json(op: w.StreamOp) -> Dict[str, Any]:
    o: Dict[str, Any] = {"kind": op.kind, "path": op.path}
    if op.type:
        o["type"] = op.type
    if op.mode:
        o["mode"] = op.mode
    if op.hash:
        o["hash"] = op.hash
    if op.target:
        o["target"] = op.target
    if op.data:
        o["content"] = op.data.decode()
    if op.base:
        o["base"] = op.base
    if op.force:
        o["force"] = True
    return o


def entries(raw: List[Dict[str, Any]]) -> List[w.Entry]:
    return [w.Entry.from_json(e) for e in raw]


def sha(s: str) -> str:
    return hashlib.sha256(s.encode()).hexdigest()


class VectorsTest(unittest.TestCase):
    def test_defaults(self) -> None:
        self.assertEqual(w.DEFAULT_IGNORE, V["default_ignore"])
        self.assertEqual(w.STAGING_PREFIX, V["staging_prefix"])

    def test_ignore(self) -> None:
        for s in V["ignore"]:
            m = w.Matcher(s["patterns"])
            for c in s["cases"]:
                self.assertEqual(m.ignored(c["path"], c["dir"]), c["ignored"], f"{s['patterns']} {c}")

    def test_ignore_files(self) -> None:
        for f in V["ignore_files"]:
            self.assertEqual(w.parse_ignore_file(f["dir"], f["data"], f.get("below", []), f.get("fold", False)), f["lines"], f)

    def test_versions(self) -> None:
        for v in V["versions"]:
            self.assertEqual(w.version(w.Entry.from_json(v["entry"])), v["version"])
        self.assertEqual(w.version(None), w.ABSENT)

    def test_plans(self) -> None:
        for i, p in enumerate(V["plans"]):
            base, local, remote = (w.new_index(entries(p[k])) for k in ("base", "local", "remote"))
            plan = w.plan_sync(base, local, remote, p["direction"], p["policy"])
            got = {
                "push": [op_json(o) for o in plan.push],
                "pull": [op_json(o) for o in plan.pull],
                "keep_both": plan.keep_both,
                "conflicts": [c.to_json() for c in plan.conflicts],
                "left_local": plan.left_local,
                "left_remote": plan.left_remote,
                "in_sync": plan.in_sync,
            }
            self.assertEqual(got, p["plan"], f"plan {i} ({p['direction']}/{p['policy']})")
            nxt = sorted(w.next_base(plan, base, local, remote).values(), key=lambda e: e.path)
            self.assertEqual([e.to_json() for e in nxt], [e.to_json() for e in entries(p["next_base"])], f"next base {i}")
            self.assertEqual([vars(b) for b in w.bulk_deletes(plan, base)], p.get("bulk_deletes", []), f"bulk deletes {i}")

    def test_scan(self) -> None:
        d = tempfile.mkdtemp()
        try:
            for f in V["scan"]["files"]:
                full = os.path.join(d, f["path"])
                os.makedirs(os.path.dirname(full), exist_ok=True)
                with open(full, "w", newline="") as fh:
                    fh.write(f["content"])
                os.chmod(full, 0o755 if f.get("exec") else 0o644)
            for link in V["scan"]["links"]:
                os.symlink(link["target"], os.path.join(d, link["path"]))
            m = w.local_matcher(d)
            got, _ = w.scan(d, m)
            want = entries(V["scan"]["entries"])
            if not w.KEEPS_EXEC:
                for e in got + want:
                    e.mode = 0
            self.assertEqual([e.to_json() for e in got], [e.to_json() for e in want])
            self.assertEqual(m.patterns, V["scan"]["patterns"])
        finally:
            shutil.rmtree(d)

    @unittest.skipUnless(os.name == "nt", "only Windows stores link targets with backslashes")
    def test_a_link_reads_with_slashes(self) -> None:
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        os.symlink("..\\target", os.path.join(d, "up"))
        self.assertEqual([e.hash for e in w.scan(d, w.Matcher())[0]], [w.hash_link("../target")])

    def test_local_matcher(self) -> None:
        """A directory in a Git repository skips what Git skips there."""
        home = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, home)
        env = {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull, "XDG_CONFIG_HOME": home}
        with mock.patch.dict(os.environ, env):
            for i, c in enumerate(V["local"]):
                top = os.path.join(home, f"repo{i}")
                os.mkdir(top)
                subprocess.run(["git", "init", "-q"], cwd=top, check=True)
                for k, v in {"core.ignorecase": "false", **c.get("config", {})}.items():
                    subprocess.run(["git", "config", k, v], cwd=top, check=True)
                for name, data in c["files"].items():
                    full = os.path.join(top, name)
                    os.makedirs(os.path.dirname(full), exist_ok=True)
                    with open(full, "wb") as fh:
                        fh.write(data.encode())
                d = os.path.join(top, c["dir"])
                got, _ = w.scan(d, w.local_matcher(d))
                self.assertEqual([e.path for e in got], c["synced"], c["name"])

    def test_rename_to_an_alias(self) -> None:
        """A rename that changes only letter case or an accent applies."""
        for old, new in (("Foo.txt", "foo.txt"), ("Src/a", "src/a"), ("caf\u00e9", "cafe\u0301")):
            d = tempfile.mkdtemp()
            self.addCleanup(shutil.rmtree, d)
            os.makedirs(os.path.dirname(os.path.join(d, old)), exist_ok=True)
            with open(os.path.join(d, old), "w") as fh:
                fh.write("one")
            was = w.scan(d, w.Matcher([]))[0][0]
            op = w.StreamOp(kind="put", path=new, type="file", mode=0o644, size=3, hash=hashlib.sha256(b"two").hexdigest(), data=b"two")
            want, expect = {new: f"f:{op.hash}"}, {new: w.ABSENT}
            if os.path.lexists(os.path.join(d, new)):
                with self.assertRaisesRegex(ValueError, "cannot hold apart"):
                    w.apply_pull(d, [op], want, expect, {})
            res = w.apply_pull(d, [op], want, expect, {}, [w.Op("delete", old, w.version(was))])
            self.assertTrue(res.applied, res)
            self.assertEqual([(e.path, e.hash) for e in w.scan(d, w.Matcher([]))[0]], [(new, op.hash)])

    def _pull(self, d: str, old: str, new: str) -> None:
        was = {e.path: e for e in w.scan(d, w.Matcher([".DS_Store"]))[0]}[old]
        op = w.StreamOp(kind="put", path=new, type="file", mode=0o644, size=3, hash=hashlib.sha256(b"two").hexdigest(), data=b"two")
        self.assertTrue(w.apply_pull(d, [op], {new: f"f:{op.hash}"}, {}, {}, [w.Op("delete", old, w.version(was))]).applied)

    def test_rename_of_a_directory_with_an_ignored_file(self) -> None:
        """It takes its new name, or the next sync would rename it back."""
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        put(d, "Docs/Sub/a", "one")
        put(d, "Docs/Sub/.DS_Store", "")
        self._pull(d, "Docs/Sub/a", "docs/sub/b")
        self.assertEqual([e.path for e in w.scan(d, w.Matcher([".DS_Store"]))[0]], ["docs/sub/b"])

    def test_rename_beside_a_hard_link(self) -> None:
        for other in ("a", "b", "zed.txt", "1"):
            d = tempfile.mkdtemp()
            self.addCleanup(shutil.rmtree, d)
            put(d, "Foo.txt", "one")
            os.link(os.path.join(d, "Foo.txt"), os.path.join(d, other))
            self._pull(d, "Foo.txt", "foo.txt")

    def test_record_keeps_the_local_id(self) -> None:
        """The CLI finds the record of a moved directory by it."""
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        file = os.path.join(d, "r.json")
        w.save_base(file, "s", "/l", ".", [], [], None)
        with open(file) as f:
            record = json.load(f)
        self.assertNotIn("local_id", record)
        put(d, "r.json", json.dumps({**record, "local_id": "d1"}))
        w.save_base(file, "s", "/l", ".", [], [], None)
        with open(file) as f:
            self.assertEqual(json.load(f)["local_id"], "d1")

    def test_empty_excludes_file(self) -> None:
        """An empty core.excludesFile names no file, so the default one is not read either."""
        home = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, home)
        top = os.path.join(home, "repo")
        os.mkdir(top)
        put(home, "git/ignore", "*.foo\n")
        with mock.patch.dict(os.environ, {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull, "XDG_CONFIG_HOME": home}):
            subprocess.run(["git", "init", "-q"], cwd=top, check=True)
            self.assertTrue(w.local_matcher(top).ignored("a.foo", False))
            subprocess.run(["git", "config", "core.excludesFile", ""], cwd=top, check=True)
            self.assertFalse(w.local_matcher(top).ignored("a.foo", False))

    def test_fetch_stream(self) -> None:
        ops = w.read_stream(base64.b64decode(V["fetch"]["stream"]))
        self.assertEqual([stream_op_json(o) for o in ops], V["fetch"]["ops"])

    def test_chunks(self) -> None:
        v = V["chunks"]
        data = b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(v["seeds"])) + bytes(v["zeros"])
        with tempfile.NamedTemporaryFile(delete_on_close=False) as f:
            f.write(data)
            f.close()
            refs, whole = ch.chunk_file(f.name)
        self.assertEqual(whole, v["sha256"])
        self.assertEqual([(r.hash, r.size) for r in refs], [(c["Hash"], c["Size"]) for c in v["chunks"]])

    def test_merges(self) -> None:
        for m in V["merges"]:
            want = m.get("merged", "").encode() if m["ok"] else None
            self.assertEqual(merge_text(m["base"].encode(), m["local"].encode(), m["remote"].encode()), want, m)

    def test_dirs(self) -> None:
        def files(paths: Optional[List[str]]) -> w.Index:
            return w.new_index(w.Entry(path=p, type="file", hash=w.hash_link(p)) for p in paths or [])

        def side(s: Dict[str, Any]) -> sd.DirSide:
            return sd.DirSide(s["dirs"], files(s["files"]), files(s["after"]))

        self.assertTrue(V["dirs"])
        for c in V["dirs"]:
            got = sd.plan_dirs(c["base"] or [], files(c["base_files"]), side(c["local"]), side(c["remote"]), c["direction"])
            self.assertEqual(vars(got), {k: v or [] for k, v in c["plan"].items()}, c["name"])

    def test_push_stream(self) -> None:
        d = tempfile.mkdtemp()
        try:
            long = f"{'d' * 60}/{'e' * 60}/long.txt"
            files = {"a.txt": ("alpha", 0o644), "run.sh": ("#!/bin/sh\n", 0o755), long: ("long", 0o644), "empty": ("", 0o644)}
            for p, (c, mode) in files.items():
                full = os.path.join(d, p)
                os.makedirs(os.path.dirname(full), exist_ok=True)
                with open(full, "w", newline="") as fh:
                    fh.write(c)
                os.chmod(full, mode)
            os.symlink("a.txt", os.path.join(d, "link"))
            idx = w.new_index(w.scan(d, w.Matcher())[0])
            for p, (_, mode) in files.items():
                idx[p].mode = mode  # Windows has none
            old = "f:" + "1" * 64
            ops = [
                w.Op("put", "a.txt", old, idx["a.txt"]),
                w.Op("put", "empty", w.ABSENT, idx["empty"]),
                w.Op("put", "link", w.ABSENT, idx["link"]),
                w.Op("put", long, w.ABSENT, idx[long]),
                w.Op("put", "run.sh", w.ABSENT, idx["run.sh"]),
                w.Op("delete", "gone.txt", old),
            ]
            stream = w.write_stream(d, ops)
            want = [
                {"kind": "put", "path": "a.txt", "type": "file", "mode": 0o644, "hash": sha("alpha"), "content": "alpha", "base": old},
                {"kind": "put", "path": "empty", "type": "file", "mode": 0o644, "hash": sha(""), "base": w.ABSENT},
                {"kind": "put", "path": "link", "type": "symlink", "target": "a.txt", "base": w.ABSENT},
                {"kind": "put", "path": long, "type": "file", "mode": 0o644, "hash": sha("long"), "content": "long", "base": w.ABSENT},
                {"kind": "put", "path": "run.sh", "type": "file", "mode": 0o755, "hash": sha("#!/bin/sh\n"), "content": "#!/bin/sh\n", "base": w.ABSENT},
                {"kind": "delete", "path": "gone.txt", "base": old},
            ]
            self.assertEqual([stream_op_json(o) for o in w.read_stream(stream)], want)
            dir_ops = [("rmdir", "old"), ("mkdir", long[:121])]
            dir_stream = w.write_stream(d, [], dir_ops)
            dirs = {"stream": base64.b64encode(dir_stream).decode(), "ops": [{"kind": k, "path": p} for k, p in dir_ops]}
            fixture = os.path.join(HERE, "wsync_push_stream.json")
            if os.environ.get("UPDATE_WSYNC_FIXTURES") == "1":
                with open(fixture, "w") as fh:
                    fh.write(json.dumps({"stream": base64.b64encode(stream).decode(), "ops": want, "dirs": dirs}, separators=(",", ":")) + "\n")
            with open(fixture) as fh:
                saved = json.load(fh)
            self.assertEqual(saved["dirs"]["ops"], dirs["ops"])
            self.assertEqual(gzip.decompress(base64.b64decode(saved["dirs"]["stream"])), gzip.decompress(dir_stream))
            self.assertEqual(saved["ops"], want, "wsync_push_stream.json is stale: rerun with UPDATE_WSYNC_FIXTURES=1")
            self.assertEqual([stream_op_json(o) for o in w.read_stream(base64.b64decode(saved["stream"]))], want)
            # The TypeScript SDK's stream reads the same here.
            ts = os.path.join(HERE, "..", "..", "sandbox-e2b", "test", "fixtures", "wsync-push-stream.json")
            if os.path.exists(ts):
                with open(ts) as fh:
                    other = json.load(fh)
                self.assertEqual([stream_op_json(o) for o in w.read_stream(base64.b64decode(other["stream"]))], other["ops"])
        finally:
            shutil.rmtree(d)

    def test_line_break_names_are_skipped(self) -> None:
        for p in ("a\nb", "a\rb", "dir/x\n"):
            self.assertFalse(w.valid_path(p), repr(p))
        if os.name == "nt":
            return  # no such names there
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        for name, body in (("ok", "1"), ("a\nb", "2")):
            with open(os.path.join(d, name), "w") as f:
                f.write(body)
        os.mkdir(os.path.join(d, "d\nir"))
        with open(os.path.join(d, "d\nir", "c"), "w") as f:
            f.write("3")
        entries, _ = w.scan(d, w.Matcher([]))
        self.assertEqual([e.path for e in entries], ["ok"])

    def test_segment_test_answers_what_path_match_does(self) -> None:
        names = ["", "a", "ab", "aba", "a.log", ".log", "log", "*", "a*", "\u00e9a", "a\nb", "[a]", "a?"]
        for p in ["a", "a*", "*a", "*", "a*a", "*.log", "**", "a**", "*a*", "?", "a?", "[ab]*", "\\*", "a\\*", "\u00e9*"]:
            for name in names:
                self.assertEqual(w._segment_test(p)(name), w.path_match(p, name), (p, name))

    def test_walk_matcher_answers_what_matcher_does(self) -> None:
        names = ["a", "b", "build", "keep", "x.log", ".git", "src", "a.go"]
        lines = ["build/", "*.log", "!keep/*.log", "/a/b", "src/**/x.log", "!/a/build/", "/b/*", "!/b/keep", "a.go/"]
        rng = random.Random(1)
        for _ in range(100):
            picked = [line for line in lines if rng.random() < 0.5]
            m = w.Matcher(picked)
            walk = w.WalkMatcher(m)
            for _ in range(200):
                p, is_dir = "/".join(rng.choices(names, k=rng.randint(1, 5))), rng.random() < 0.5
                self.assertEqual(walk.ignored(p, is_dir), m.ignored(p, is_dir), (picked, p, is_dir))

    def test_untrusted_manifest_entries_are_dropped(self) -> None:
        h = "a" * 64
        m = w.Matcher(["*.secret"])
        cases = [
            (w.Entry(path="src/main.py", type="file", hash=h), True),
            (w.Entry(path="ln", type="symlink", hash=h), True),
            (w.Entry(path=".git/hooks/post-checkout", type="file", hash=h, mode=0o755), False),
            (w.Entry(path=w.STAGING_PREFIX + "chunks/x", type="file", hash=h), False),
            (w.Entry(path="k.secret", type="file", hash=h), False),
            (w.Entry(path="../escape", type="file", hash=h), False),
            (w.Entry(path="a\nb", type="file", hash=h), False),
            (w.Entry(path="f", type="file", hash="nope"), False),
        ]
        for e, want in cases:
            self.assertEqual(w.syncable_remote_entry(e, m), want, e.path)

    def test_pull_trades_directory_and_file(self) -> None:
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        os.mkdir(os.path.join(d, "a"))
        with open(os.path.join(d, "a", "b"), "w") as f:
            f.write("b")
        os.chmod(os.path.join(d, "a", "b"), 0o644)

        def file_op(p: str, body: str) -> w.StreamOp:
            data = body.encode()
            return w.StreamOp(kind="put", path=p, type="file", mode=0o644, size=len(data), hash=hashlib.sha256(data).hexdigest(), data=data)

        def version_of(body: str) -> str:
            return w.version(w.Entry(path="", type="file", mode=0o644, hash=hashlib.sha256(body.encode()).hexdigest()))

        put = file_op("a", "now a file")
        res = w.apply_pull(d, [put], {"a": w.stream_op_version(put)}, {"a": w.ABSENT}, {}, [w.Op("delete", "a/b", version_of("b"))])
        self.assertTrue(res.applied, res)
        with open(os.path.join(d, "a")) as f:
            self.assertEqual(f.read(), "now a file")
        back = file_op("a/e", "e")
        res = w.apply_pull(d, [back], {"a/e": w.stream_op_version(back)}, {"a/e": w.ABSENT}, {}, [w.Op("delete", "a", version_of("now a file"))])
        self.assertTrue(res.applied, res)
        with open(os.path.join(d, "a", "e")) as f:
            self.assertEqual(f.read(), "e")

    def test_pulled_link_cannot_climb_through_a_link(self) -> None:
        def pull(links: Dict[str, str]) -> w.ApplyResult:
            d = tempfile.mkdtemp()
            self.addCleanup(shutil.rmtree, d)
            ops = [w.StreamOp(kind="put", path=p, type="symlink", target=t) for p, t in links.items()]
            return w.apply_pull(d, ops, {o.path: w.stream_op_version(o) for o in ops}, {o.path: w.ABSENT for o in ops}, {})

        with self.assertRaisesRegex(ValueError, "climbs out of another link"):
            pull({"a/b/l1": "../..", "l2": "a/b/l1/../.."})
        with self.assertRaisesRegex(ValueError, "climbs out of another link"):
            pull({"a/b/l1": "../..", "l2": "a/b/l1/c/../../.."})
        self.assertTrue(pull({"a/b/l1": "../..", "l3": "a/b/l1/x"}).applied)
        self.assertTrue(pull({"a/b/up": "../c"}).applied)

    def test_pull_refuses_a_path_beneath_a_link_it_writes(self) -> None:
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        os.mkdir(os.path.join(d, "keep"))
        data = b"evil"
        ops = [
            w.StreamOp(kind="put", path="l", type="symlink", target="keep"),
            w.StreamOp(kind="put", path="l/x", type="file", mode=0o644, size=len(data), hash=hashlib.sha256(data).hexdigest(), data=data),
        ]
        with self.assertRaisesRegex(ValueError, "is beneath l, which the same sync writes"):
            w.apply_pull(d, ops, {o.path: w.stream_op_version(o) for o in ops}, {o.path: w.ABSENT for o in ops}, {})
        self.assertFalse(os.path.lexists(os.path.join(d, "keep", "x")))
        self.assertFalse(os.path.lexists(os.path.join(d, "l")))

    def test_pull_refuses_paths_differing_only_in_case(self) -> None:
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        open(os.path.join(d, "probe"), "w").close()
        insensitive = os.path.exists(os.path.join(d, "PROBE"))
        os.remove(os.path.join(d, "probe"))
        ops = []
        for name, body in (("README", b"upper"), ("readme", b"lower")):
            ops.append(w.StreamOp(kind="put", path=name, type="file", mode=0o644, size=len(body), hash=hashlib.sha256(body).hexdigest(), data=body))

        def pull() -> w.ApplyResult:
            return w.apply_pull(d, ops, {o.path: w.stream_op_version(o) for o in ops}, {o.path: w.ABSENT for o in ops}, {})

        if insensitive:
            with self.assertRaisesRegex(ValueError, "differ only in letter case"):
                pull()
            self.assertEqual(os.listdir(d), [])
        else:
            self.assertEqual(pull().written, 2)

    def test_pulled_file_takes_only_the_executable_bit(self) -> None:
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        ops = []
        for name, mode in (("open.txt", 0o666), ("run.sh", 0o777), ("locked.txt", 0)):
            data = name.encode()
            ops.append(w.StreamOp(kind="put", path=name, type="file", mode=mode, size=len(data), hash=hashlib.sha256(data).hexdigest(), data=data))
        res = w.apply_pull(d, ops, {o.path: w.stream_op_version(o) for o in ops}, {o.path: w.ABSENT for o in ops}, {})
        self.assertTrue(res.applied, res)
        if not w.KEEPS_EXEC:
            return
        modes = [stat.S_IMODE(os.stat(os.path.join(d, n)).st_mode) for n in ("open.txt", "run.sh", "locked.txt")]
        self.assertEqual(modes, [0o644, 0o755, 0o644])

    def test_git_case_staging_names_and_non_utf8_are_never_synced(self) -> None:
        m = w.Matcher([])
        uid = "0f8fad5b-d9cb-469f-a165-70867728950e"

        def entry(p: str) -> w.Entry:
            return w.Entry(path=p, type="file", mode=0o644, hash="a" * 64)

        for p in (".GIT/hooks/pre-commit", "sub/.Git/config", f"app/{w.STAGING_PREFIX}{uid}/0", f"app/{w.STAGING_PREFIX}bundle-{uid}", "dir/caf\ufffd.txt", "dir/caf\udce9.txt"):
            self.assertFalse(w.syncable_remote_entry(entry(p), m), p)
        for p in (".github/ci.yml", f"app/{w.STAGING_PREFIX}notes/n", "dir/caf\u00e9.txt"):
            self.assertTrue(w.syncable_remote_entry(entry(p), m), p)

    def test_nested_ignore_in_glob_named_directory(self) -> None:
        cases = [
            ("app/[slug]", "generated/\n", "app/[slug]/generated", True, True),
            ("app/[slug]", "generated/\n", "app/s/generated", True, False),
            ("notes[", "tmp\n", "notes[/deep/tmp", False, True),
            ("a*b?\\c", "out\n", "a*b?\\c/out", False, True),
            ("a*b?\\c", "out\n", "aXbY\\c/out", False, False),
        ]
        for d, data, p, is_dir, want in cases:
            m = w.Matcher(w.parse_ignore_file(d, data))
            self.assertEqual(m.ignored(p, is_dir), want, f"{d} {p}")

    def test_paths_and_workspace(self) -> None:
        self.assertFalse(w.valid_path("../x"))
        self.assertFalse(w.valid_path("a//b"))
        self.assertTrue(w.valid_path("a/b"))
        self.assertEqual(w.workspace_rel("/workspace/app/"), "app")
        self.assertEqual(w.workspace_rel(None), ".")
        with self.assertRaises(ValueError):
            w.workspace_rel("/etc")
        with self.assertRaises(ValueError):
            w.workspace_rel("../up")


# ---- Sandbox.sync against a fake data plane -----------------------------------

API = "https://api.gregale.test"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"


class _Response:
    def __init__(self, status: int, body: bytes, headers: Optional[Dict[str, str]] = None) -> None:
        self.status = status
        self.headers = headers or {"Content-Type": "application/json"}
        self._body = io.BytesIO(body)

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self) -> None:
        pass


def _json(status: int, body: Any) -> _Response:
    return _Response(status, json.dumps(body).encode())


class _Events:
    """An open event stream; emit adds an event and close ends it."""

    def __init__(self, open_streams: List["_Events"]) -> None:
        self.status, self.headers = 200, {"Content-Type": "text/event-stream"}
        self._lines: "queue.Queue[Optional[bytes]]" = queue.Queue()
        self._open = open_streams
        open_streams.append(self)

    def emit(self, event: str, data: Any) -> None:
        for line in (f"event: {event}\n", f"data: {json.dumps(data)}\n", "\n"):
            self._lines.put(line.encode())

    def __iter__(self):
        return iter(self._lines.get, None)

    def close(self) -> None:
        if self in self._open:
            self._open.remove(self)
        self._lines.put(None)


def take_dirs(gz: bytes) -> Tuple[bytes, List[str], List[str]]:
    """Takes the directory entries out of a push stream; read_stream, which pulls read with, refuses them."""
    files, remove, make = io.BytesIO(), [], []
    with tarfile.open(fileobj=io.BytesIO(gz), mode="r:gz") as tr, tarfile.open(fileobj=files, mode="w:gz", format=tarfile.PAX_FORMAT) as tw:
        for ti in tr:
            if ti.isdir():
                assert "GREGALE.sync.base" not in ti.pax_headers
                (remove if ti.pax_headers["GREGALE.sync.op"] == "rmdir" else make).append(ti.name)
            else:
                tw.addfile(ti, tr.extractfile(ti) if ti.isreg() else None)
    return files.getvalue(), remove, make


class FakeSandbox:
    """A session whose /workspace is a real directory, applying pushes the way guest-init does."""

    def __init__(self, workspace: str) -> None:
        self.workspace = workspace
        self.calls: List[str] = []
        self.before_sync: Optional[Callable[[], None]] = None
        #: The chunk store guest-init keeps, and the bytes it was sent.
        self.store: Dict[str, bytes] = {}
        self.sent_bytes = 0
        #: False for a sandbox from before chunks.
        self.chunked = True
        #: How it takes empty directories: "refused" by a gateway from before
        #: them, "unknown" to its guest.
        self.dirs = "synced"
        self.state = "ready"
        #: The open files:watch streams.
        self.watches: List["_Events"] = []
        #: The executable files, where the system running the tests has no such bit.
        self.execs: Set[str] = set()
        #: Calls to refuse with a 503, by path; one is used up per call.
        self.fail: List[str] = []

    def _scan(self, d: str, matcher: w.Matcher, dirs: Optional[w.Dirs] = None) -> Tuple[List[w.Entry], int]:
        got, total = w.scan(d, matcher, dirs=dirs)
        for e in got:
            w.recall_exec(e, self._rel(d, e.path) in self.execs)
        return got, total

    def _rel(self, d: str, p: str) -> str:
        return os.path.relpath(os.path.join(d, p), self.workspace).replace(os.sep, "/")

    def _index(self, full: str) -> None:
        if not os.path.isfile(full):
            return
        with open(full, "rb") as f:
            for r in ch.chunk_file(full)[0]:
                self.store[r.hash] = f.read(r.size)

    def opts(self) -> Dict[str, Any]:
        return {"api_key": "key-1", "api_base": API, "transport": self.transport}

    def transport(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> _Response:
        u = urlsplit(url)
        if method == "GET" and u.path == f"/v1/sandboxes/{ID}":
            return _json(200, {"id": ID, "state": self.state, "kind": "ephemeral", "token": "tok", "token_expires_at": "2099-01-01T00:00:00Z"})
        if u.path == f"/v1/sandboxes/{ID}/ports":
            return _json(200, {"items": []})
        sub = u.path[len(f"/v1/sandboxes/{ID}") :]
        self.calls.append(f"{method} {sub}")
        if sub.startswith("/files:chunks-") and not self.chunked:
            return _json(501, {"status": 501, "code": "sandbox_unsupported", "detail": "not here"})
        if sub == "/files:watch":
            self.calls.append(u.query)
            events = _Events(self.watches)
            events.emit("ready", {})
            return events  # type: ignore[return-value]
        if sub in self.fail:
            self.fail.remove(sub)
            return _json(503, {})
        if self.state == "closed":
            return _json(404, {"status": 404, "code": "sandbox_not_found", "detail": "closed"})
        if sub == "/files:manifest":
            req = json.loads(body or b"{}")
            if req.get("dirs") and self.dirs == "refused":
                return _json(400, {"status": 400, "code": "validation_failed", "detail": 'unknown field "dirs"'})
            if not os.path.isdir(os.path.join(self.workspace, req["path"])):
                return _json(404, {"status": 404, "code": "sandbox_entry_not_found", "detail": "no such directory"})
            dirs: w.Dirs = {}
            got, total = self._scan(os.path.join(self.workspace, req["path"]), w.Matcher(req["ignore"]), dirs)
            lines = [json.dumps(e.to_json()) for e in got]
            end: Dict[str, Any] = {"entries": len(got), "bytes": total}
            if req.get("dirs") and self.dirs == "synced":
                lines += [json.dumps({"path": p, "type": "dir", "hash": "", "size": int(skips)}) for p, skips in dirs.items()]
                end["dirs"] = True
            lines.append(json.dumps({"end": end}))
            return _Response(200, ("\n".join(lines) + "\n").encode())
        d = os.path.join(self.workspace, parse_qs(u.query).get("path", ["."])[0])
        if sub == "/files:fetch":
            want = [p for p in (body or b"").decode().split("\n") if p]
            idx = w.new_index(self._scan(d, w.Matcher())[0])
            ops = [w.Op("put", p, w.ABSENT, idx[p]) for p in want]
            for op in ops:
                if "chunked=true" in u.query and op.entry and op.entry.size >= ch.CHUNK_THRESHOLD:
                    op.chunks = ch.chunk_file(os.path.join(d, op.path))[0]
            return _Response(200, w.write_stream(d, ops))
        if sub == "/files:chunks-missing":
            req = json.loads(body or b"{}")
            for p in req["sources"]:
                self._index(os.path.join(d, p))
            return _json(200, {"missing": [h for h in req["hashes"] if h not in self.store]})
        if sub == "/files:chunks-put":
            for h, data in ch.read_chunk_tar(body or b"", 4096):
                assert hashlib.sha256(data).hexdigest() == h
                self.store[h] = data
                self.sent_bytes += len(data)
            return _json(200, {})
        if sub == "/files:chunks-get":
            for e in w.scan(d, w.Matcher())[0]:
                self._index(os.path.join(d, e.path))
            return _Response(200, ch.write_chunk_tar([(h, self.store[h]) for h in (body or b"").decode().split()]))
        if sub == "/files:sync":
            if self.before_sync:
                self.before_sync()
            files, remove, make = take_dirs(body or b"")
            assert self.dirs == "synced" or not remove + make
            os.makedirs(d, exist_ok=True)
            ops = w.read_stream(files)
            for o in ops:
                if o.chunks is None:
                    continue
                if any(c.hash not in self.store for c in o.chunks):
                    return _json(409, {"status": 409, "code": "sandbox_sync_missing_chunks", "detail": "send the chunks again"})
                o.data = b"".join(self.store[c.hash] for c in o.chunks)
            puts = [o for o in ops if o.kind == "put"]
            applied = w.apply_pull(d, puts, {o.path: w.stream_op_version(o) for o in puts}, {o.path: o.base or w.ABSENT for o in puts}, {})
            if not applied.applied:
                return _json(409, {"status": 409, "code": "sandbox_sync_conflict", "detail": "changed", "sync_conflicts": [c.to_json() for c in applied.conflicts]})
            deleted = w.apply_deletes(d, [w.Op("delete", o.path, o.base or w.ABSENT) for o in ops if o.kind == "delete"])
            sd.apply_dirs(d, remove, make)
            self.execs -= {self._rel(d, o.path) for o in ops}
            self.execs |= {self._rel(d, o.path) for o in puts if o.type == "file" and (o.mode or 0) & 0o111}
            return _json(200, {"written": applied.written, "deleted": deleted.deleted, "bytes": applied.bytes})
        return _json(404, {"code": "not_found"})


def put(root: str, rel: str, content: str) -> None:
    full = os.path.join(root, rel)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", newline="") as f:
        f.write(content)


def read(root: str, rel: str) -> str:
    with open(os.path.join(root, rel)) as f:
        return f.read()


class SandboxSyncTest(unittest.TestCase):
    def setUp(self) -> None:
        self.local, self.remote, self.state = tempfile.mkdtemp(), tempfile.mkdtemp(), tempfile.mkdtemp()

    def tearDown(self) -> None:
        for d in (self.local, self.remote, self.state):
            shutil.rmtree(d, ignore_errors=True)

    def sync(self, *, dirs: str = "synced", **opts: Any) -> Any:
        fake = FakeSandbox(self.remote)
        fake.dirs = dirs
        return Sandbox.connect(ID, **fake.opts()).sync(self.local, state_dir=self.state, **opts)

    def test_a_fork_compares_with_its_sources_last_sync(self) -> None:
        for link in ({"forked_from": ID}, {"checkpoint_id": "cp-1"}):
            with self.subTest(link):
                self.tearDown()
                self.setUp()
                for p, text in {"a.txt": "one\ntwo\nthree\n", "b.txt": "b", "c.txt": "c", "gone.txt": "g"}.items():
                    put(self.local, p, text)
                self.assertIsNone(self.sync().inherited_from)
                taken = datetime.datetime.fromtimestamp(time.time() + 0.001, datetime.timezone.utc).isoformat().replace("+00:00", "Z")

                def start(sandbox_id: str) -> Tuple[Any, str]:
                    workspace = tempfile.mkdtemp()
                    self.addCleanup(shutil.rmtree, workspace, ignore_errors=True)
                    shutil.copytree(self.remote, workspace, dirs_exist_ok=True)
                    fake = FakeSandbox(workspace)

                    def transport(method: str, url: str, *rest: Any) -> Any:
                        if url.endswith("/v1/sandbox-checkpoints/cp-1"):
                            return _json(200, {"source_sandbox_id": ID, "created_at": taken})
                        res = fake.transport(method, url.replace(sandbox_id, ID), *rest)
                        if not url.endswith(f"/v1/sandboxes/{sandbox_id}"):
                            return res
                        return _json(200, {**json.loads(res.read()), "id": sandbox_id, "created_at": taken, **link})

                    return Sandbox.connect(sandbox_id, **{**fake.opts(), "transport": transport}), workspace

                fork, forked = start("1b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10")
                stale, _ = start("2b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10")
                # After a push that failed, the source's contents still merge
                # the edits of both sides.
                failed, there = start("3b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10")
                put(self.local, "c.txt", "mine")
                with mock.patch.object(sync_module, "_push", side_effect=SandboxException("down")), self.assertRaises(SandboxException):
                    failed.sync(self.local, state_dir=self.state)
                put(self.local, "a.txt", "ONE\ntwo\nthree\n")
                put(there, "a.txt", "one\ntwo\nTHREE\n")
                self.assertEqual(failed.sync(self.local, state_dir=self.state).merged, ["a.txt"])
                put(self.local, "a.txt", "ONE\ntwo\nthree\n")
                put(self.local, "c.txt", "mine")
                put(forked, "a.txt", "one\ntwo\nTHREE\n")
                put(forked, "b.txt", "fork")
                os.remove(os.path.join(forked, "gone.txt"))
                r = fork.sync(self.local, state_dir=self.state)
                self.assertTrue(r.applied, r.conflicts)
                self.assertEqual(r.inherited_from, ID)
                for d in (self.local, forked):
                    self.assertEqual([read(d, p) for p in ("a.txt", "b.txt", "c.txt")], ["ONE\ntwo\nTHREE\n", "fork", "mine"])
                    self.assertFalse(os.path.exists(os.path.join(d, "gone.txt")))

                # Synced again since the fork was taken: its older files are
                # not edits.
                time.sleep(0.005)
                self.assertTrue(self.sync(on_conflict="local").applied)
                r = stale.sync(self.local, state_dir=self.state)
                self.assertFalse(r.applied)
                self.assertEqual([c.path for c in r.conflicts], ["a.txt", "b.txt", "c.txt"])
                self.assertEqual(read(self.local, "b.txt"), "fork")

    def test_clock_offset_trusts_this_clock_within_the_headers_second(self) -> None:
        date, at = "Fri, 25 Dec 2026 10:00:00 GMT", datetime.datetime(2026, 12, 25, 10, tzinfo=datetime.timezone.utc).timestamp()
        self.assertEqual(clock_offset(at + 0.5, at + 0.7, date), 0)
        self.assertEqual(clock_offset(at - 60, at - 59, date), 59)
        self.assertEqual(clock_offset(at + 60, at + 61, date), -59)
        self.assertEqual(clock_offset(at, at, None), 0)

    def test_run_synced_sends_edits_and_brings_files_back(self) -> None:
        put(self.local, "a.txt", "mine")
        fake = FakeSandbox(self.remote)
        runs: List[Dict[str, Any]] = []

        def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> Any:
            u = urlsplit(url)
            if method == "POST" and u.path.endswith("/exec"):
                self.assertEqual(read(self.remote, "a.txt"), "mine")
                runs.append(json.loads(body or b"{}"))
                put(self.remote, "report.txt", "r")
                return _json(200, {"handle": "c1"})
            if u.path.endswith("/exec/c1"):
                first = parse_qs(u.query)["stdout_offset"] == ["0"]
                out = base64.b64encode(b"out\n").decode() if first else ""
                return _json(200, {"handle": "c1", "running": False, "exit_code": 2, "stdout": out, "stderr": "", "stdout_offset": 4, "stderr_offset": 0})
            return fake.transport(method, url, headers, body, timeout)

        sb = Sandbox.connect(ID, **{**fake.opts(), "transport": transport})
        r = sb.run_synced(self.local, ["npm", "test"], state_dir=self.state)
        self.assertEqual((r.command.exit_code, r.command.stdout, r.after.applied), (2, "out\n", True))
        self.assertEqual((runs[0]["cmd"], runs[0]["workdir"]), (["npm", "test"], "/workspace"))
        self.assertEqual(read(self.local, "report.txt"), "r")
        with self.assertRaises(TypeError):
            sb.run_synced(self.local, "x", dry_run=True)

        put(self.local, "a.txt", "here")
        put(self.remote, "a.txt", "there")
        r = sb.run_synced(self.local, "npm test", state_dir=self.state)
        self.assertFalse(r.before.applied)
        self.assertIsNone(r.command)
        self.assertEqual(len(runs), 1)

    def test_only_syncs_the_picked_paths_at_the_reviewed_version(self) -> None:
        for p in ("src/a", "src/b", "c", "d"):
            put(self.local, p, "one")
        sb = Sandbox.connect(ID, **FakeSandbox(self.remote).opts())
        sb.sync(self.local, state_dir=self.state)
        for p in ("src/a", "src/b", "c"):
            put(self.remote, p, "theirs")
        put(self.local, "d", "mine")
        plan = sb.sync(self.local, state_dir=self.state, dry_run=True)
        version = next(o.version for o in plan.planned if o.path == "c")
        self.assertTrue(version)

        r = sb.sync(self.local, state_dir=self.state, only=["./src/"])
        self.assertEqual((r.applied, r.left_out, r.in_sync), (True, ["c", "d"], 0))
        self.assertEqual([read(self.local, "src/a"), read(self.local, "src/b"), read(self.local, "c"), read(self.remote, "d")], ["theirs", "theirs", "one", "one"])

        put(self.remote, "c", "changed since")
        with self.assertRaisesRegex(Exception, "changed c since"):
            sb.sync(self.local, state_dir=self.state, only=[SyncSelected("c", version)])
        with self.assertRaises(ValueError):
            sb.sync(self.local, state_dir=self.state, only=["../x"])
        self.assertEqual(read(self.local, "c"), "one")

        r = sb.sync(self.local, state_dir=self.state)
        self.assertEqual((r.applied, r.left_out, read(self.local, "c"), read(self.remote, "d")), (True, [], "changed since", "mine"))

    def test_a_system_without_an_executable_bit_keeps_the_sandboxs(self) -> None:
        fake = FakeSandbox(self.remote)
        sb = Sandbox.connect(ID, **fake.opts())
        with mock.patch.object(w, "KEEPS_EXEC", False):
            put(self.remote, "run.sh", "one")
            put(self.remote, "same.sh", "same")
            put(self.remote, "mine.sh", "theirs")
            put(self.local, "same.sh", "same")
            put(self.local, "mine.sh", "mine")
            fake.execs = {"run.sh", "same.sh", "mine.sh"}

            def step(planned: List[str], execs: str = "mine.sh run.sh same.sh", **opts: Any) -> Any:
                r = sb.sync(self.local, state_dir=self.state, **opts)
                self.assertEqual((r.applied, r.conflicts, [f"{o.side} {o.op} {o.path}" for o in r.planned]), (True, [], planned))
                self.assertEqual(" ".join(sorted(fake.execs)), execs)
                return r

            # mine.sh differs on the first sync, and the sandbox's is replaced.
            step(["pull put run.sh", "push put mine.sh"], on_conflict="local")
            step([])
            put(self.local, "run.sh", "two")
            step(["push put run.sh"])
            put(self.remote, "run.sh", "three")
            step(["pull put run.sh"])
            # Renamed here.
            os.rename(os.path.join(self.local, "run.sh"), os.path.join(self.local, "tool.sh"))
            step(["push delete run.sh", "push put tool.sh"], "mine.sh same.sh tool.sh")
            # Deleted there, and brought back here.
            os.remove(os.path.join(self.remote, "tool.sh"))
            fake.execs.discard("tool.sh")
            r = step(["pull delete tool.sh"], "mine.sh same.sh")
            self.assertTrue(undo_sync(self.local, from_id=r.kept_as, state_dir=self.state).applied)
            step(["push put tool.sh"], "mine.sh same.sh tool.sh")
            step([], "mine.sh same.sh tool.sh")

    def test_pulls_links_to_directories(self) -> None:
        put(self.remote, "v1/f", "one")
        w.make_link("v1", os.path.join(self.remote, "now"), True)
        w.make_link("now", os.path.join(self.remote, "also"), True)
        self.assertTrue(self.sync().applied)
        self.assertEqual([read(self.local, p) for p in ("now/f", "also/f")], ["one", "one"])
        put(self.remote, "deep/v2/f", "two")
        os.remove(os.path.join(self.remote, "now"))
        w.make_link("deep/v2", os.path.join(self.remote, "now"), True)
        r = self.sync()
        self.assertEqual((r.applied, [o.path for o in r.planned]), (True, ["deep/v2/f", "now"]))
        self.assertEqual(read(self.local, "also/f"), "two")
        self.assertTrue(undo_sync(self.local, from_id=r.kept_as, state_dir=self.state).applied)
        self.assertEqual(read(self.local, "now/f"), "one")
        self.assertEqual([o.path for o in self.sync().planned], ["now"])
        self.assertEqual(read(self.remote, "also/f"), "one")

    def test_an_account_that_may_not_make_links_gets_the_files(self) -> None:
        put(self.local, "was", "file")
        self.assertTrue(self.sync().applied)
        os.remove(os.path.join(self.remote, "was"))
        put(self.remote, "f", "one")
        for name in ("was", "link"):
            w.make_link("f", os.path.join(self.remote, name), False)
        left = [w.Skipped(p, w.SKIPPED_LINK) for p in ("link", "was")]
        with mock.patch.object(w, "can_link", return_value=False):
            r = self.sync()
            self.assertEqual((r.applied, r.skipped, [f"{o.side} {o.op} {o.path}" for o in r.planned]), (True, left, ["pull put f"]))
            r = self.sync()
            self.assertEqual((r.applied, r.skipped, r.planned, r.in_sync), (True, left, [], 1))
        self.assertEqual((read(self.local, "was"), os.path.lexists(os.path.join(self.local, "link"))), ("file", False))
        r = self.sync()
        self.assertEqual((r.applied, r.skipped, [o.path for o in r.planned]), (True, [], ["link", "was"]))
        self.assertEqual([read(self.local, p) for p in ("link", "was")], ["one", "one"])

        # A link such an account deletes is kept as its target.
        os.remove(os.path.join(self.remote, "link"))
        with mock.patch.object(w, "make_link", side_effect=PermissionError):
            r = self.sync()
        self.assertEqual((r.applied, os.path.lexists(os.path.join(self.local, "link"))), (True, False))
        self.assertTrue(undo_sync(self.local, from_id=r.kept_as, state_dir=self.state).applied)
        self.assertEqual(w.read_link(os.path.join(self.local, "link")), "f")

    @unittest.skipIf(os.name == "nt" or os.geteuid() == 0, "needs a user whose permissions count")
    def test_leaves_out_what_it_cannot_read_and_names_it(self) -> None:
        locked = ["locked [1] ", "shut"]

        def modes(file: int, folder: int) -> None:
            os.chmod(os.path.join(self.local, locked[0]), file)
            os.chmod(os.path.join(self.local, locked[1]), folder)

        for p in (locked[0], "shut/a", "b"):
            put(self.local, p, "one")
        self.assertEqual(self.sync().skipped, [])
        modes(0, 0)
        self.addCleanup(lambda: os.path.exists(os.path.join(self.local, "shut")) and modes(0o644, 0o755))
        put(self.local, "b", "two")
        r = self.sync()
        self.assertEqual((r.applied, r.skipped), (True, [w.Skipped(p, w.SKIPPED_UNREADABLE) for p in locked]))
        self.assertEqual([(o.side, o.op, o.path) for o in r.planned], [("push", "put", "b")])
        self.assertEqual([read(self.remote, p) for p in (locked[0], "shut/a", "b")], ["one", "one", "two"])

        # What the sandbox changed meanwhile comes here once they can be read.
        put(self.remote, locked[0], "theirs")
        os.remove(os.path.join(self.remote, "shut/a"))
        r = self.sync()
        self.assertEqual((r.applied, r.planned, r.in_sync), (True, [], 1))
        with self.assertRaisesRegex(SandboxException, "shut/a cannot be read here"):
            self.sync(only=[SyncSelected("shut/a", "x")])
        modes(0o644, 0o755)
        r = self.sync()
        self.assertEqual((r.applied, r.skipped, r.conflicts), (True, [], []))
        self.assertEqual([(o.side, o.op, o.path) for o in r.planned], [("pull", "put", locked[0]), ("pull", "delete", "shut/a"), ("pull", "mkdir", "shut")])
        self.assertEqual(read(self.local, locked[0]), "theirs")

    @unittest.skipIf(os.name == "nt" or os.geteuid() == 0, "needs a user whose permissions count")
    def test_sends_nothing_past_an_ignore_file_it_cannot_read(self) -> None:
        put(self.local, "svc/.gitignore", ".env\n")
        put(self.local, "svc/.env", "secret")
        os.chmod(os.path.join(self.local, "svc/.gitignore"), 0)
        with self.assertRaisesRegex(PermissionError, r"svc/\.gitignore"):
            self.sync()
        self.assertEqual(os.listdir(self.remote), [])

    def test_names_unreadable_paths_that_are_too_many(self) -> None:
        skipped = [w.Skipped(f"m/{i}", w.SKIPPED_UNREADABLE) for i in range(w.MAX_PATTERNS + 1)]
        with self.assertRaisesRegex(ValueError, "4097 files or directories cannot be read, such as m/0, "):
            w.Unreadable(skipped).exclude(w.Matcher())

    def test_two_way_sync_conflicts_and_keep_both(self) -> None:
        put(self.local, "src/a.py", "a1")
        put(self.local, "node_modules/x/i.js", "skip")
        put(self.local, ".gitignore", "out/\n")
        put(self.local, "out/b.js", "skip")
        put(self.local, "del.txt", "d")
        fake = FakeSandbox(self.remote)
        sb = Sandbox.connect(ID, **fake.opts())

        r = sb.sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        self.assertEqual((r.pushed.written, r.pushed.deleted, r.pushed.bytes), (3, 0, 8))
        self.assertEqual(read(self.remote, "src/a.py"), "a1")
        self.assertFalse(os.path.exists(os.path.join(self.remote, "node_modules")))
        self.assertFalse(os.path.exists(os.path.join(self.remote, "out")))

        fake.calls.clear()
        r = sb.sync(self.local, state_dir=self.state)
        self.assertEqual(r.in_sync, 3)
        self.assertEqual(fake.calls, ["POST /files:manifest"])

        put(self.local, "src/a.py", "a2")
        put(self.remote, "src/new.py", "n")
        os.remove(os.path.join(self.remote, "del.txt"))
        r = sb.sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        self.assertEqual(read(self.remote, "src/a.py"), "a2")
        self.assertEqual(read(self.local, "src/new.py"), "n")
        self.assertFalse(os.path.exists(os.path.join(self.local, "del.txt")))
        self.assertEqual((r.pulled.written, r.pulled.deleted, r.pulled.bytes), (1, 1, 1))

        put(self.local, "src/a.py", "local")
        put(self.remote, "src/a.py", "remote")
        r = sb.sync(self.local, state_dir=self.state)
        self.assertFalse(r.applied)
        self.assertEqual(r.conflicts[0].path, "src/a.py")
        self.assertEqual(read(self.remote, "src/a.py"), "remote")

        r = sb.sync(self.local, state_dir=self.state, on_conflict="keep-both", dry_run=True)
        self.assertEqual(
            [(p.side, p.op, p.path) for p in r.planned],
            [("pull", "put", "src/a.py.remote-conflict"), ("push", "put", "src/a.py"), ("push", "put", "src/a.py.remote-conflict")],
        )
        self.assertFalse(os.path.exists(os.path.join(self.local, "src/a.py.remote-conflict")))

        r = sb.sync(self.local, state_dir=self.state, on_conflict="keep-both")
        self.assertTrue(r.applied)
        self.assertEqual(read(self.local, "src/a.py.remote-conflict"), "remote")
        self.assertEqual(read(self.remote, "src/a.py"), "local")
        self.assertEqual(read(self.remote, "src/a.py.remote-conflict"), "remote")
        self.assertEqual(sb.sync(self.local, state_dir=self.state).planned, [])

        # The base file is the CLI's: same place, same shape.
        files = [f for f in os.listdir(self.state) if f.endswith(".json")]
        self.assertEqual(files, [os.path.basename(w.base_path(self.state, ID, os.path.abspath(self.local), "."))])
        with open(os.path.join(self.state, files[0])) as f:
            saved = json.load(f)
        self.assertEqual((saved["version"], saved["sandbox_id"], saved["remote"]), (1, ID, "."))

    def _write(self, root: str, data: bytes) -> None:
        with open(os.path.join(root, "big.bin"), "wb") as f:
            f.write(data)

    def _read(self, root: str) -> bytes:
        with open(os.path.join(root, "big.bin"), "rb") as f:
            return f.read()

    def test_large_file_sends_only_changed_chunks(self) -> None:
        data = b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(32768))
        edited = data[: 1 << 19] + b"an edit" + data[1 << 19 :]
        self._write(self.local, data)
        fake = FakeSandbox(self.remote)
        sb = Sandbox.connect(ID, **fake.opts())
        # New to the sandbox: whole, as cutting would save nothing.
        r = sb.sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        self.assertIsNone(r.pushed.chunks)
        self.assertNotIn("POST /files:chunks-missing", fake.calls)
        # An edit goes up as the chunks around it, over a failed call and a
        # chunk the sandbox dropped.
        self._write(self.local, edited)
        fake.fail = ["/files:chunks-put"]
        fake.before_sync = lambda: (fake.store.clear(), setattr(fake, "before_sync", None))[0]
        r = sb.sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        assert r.pushed.chunks is not None
        self.assertEqual(self._read(self.remote), edited)
        self.assertEqual(fake.calls.count("POST /files:sync"), 3)
        self.assertLessEqual(r.pushed.chunks.transferred, 3)
        self.assertGreater(r.pushed.chunks.reused, 3)
        self.assertLess(fake.sent_bytes, len(data))
        # And down the same way.
        self._write(self.remote, data)
        r = sb.sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        assert r.pulled.chunks is not None
        self.assertLessEqual(r.pulled.chunks.transferred, 3)
        self.assertGreater(r.pulled.chunks.reused, 3)
        self.assertEqual(self._read(self.local), data)

    def test_new_large_files_go_in_chunks_past_the_memory_limit(self) -> None:
        data = b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(16384))
        self._write(self.local, data)
        with mock.patch("gregale_sandbox_e2b.sync.SYNC_MAX_TRANSFER_BYTES", 300 << 10):
            r = Sandbox.connect(ID, **FakeSandbox(self.remote).opts()).sync(self.local, state_dir=self.state)
        self.assertTrue(r.applied)
        assert r.pushed.chunks is not None
        self.assertEqual((r.pushed.chunks.transferred, r.pushed.chunks.reused), (r.pushed.chunks.chunks, 0))
        self.assertEqual(self._read(self.remote), data)

    def test_a_sandbox_from_before_chunks_gets_whole_files(self) -> None:
        data = b"".join(hashlib.sha256(str(i).encode()).digest() for i in range(16384))
        fake = FakeSandbox(self.remote)
        fake.chunked = False
        sb = Sandbox.connect(ID, **fake.opts())
        for content in (data, data + b"more"):
            self._write(self.local, content)
            r = sb.sync(self.local, state_dir=self.state)
            self.assertTrue(r.applied)
            self.assertIsNone(r.pushed.chunks)
            self.assertEqual(self._read(self.remote), content)
        self.assertEqual(fake.calls.count("POST /files:chunks-missing"), 1)

    def test_a_wrong_chunk_writes_nothing(self) -> None:
        self._write(self.remote, bytes(range(256)) * 1200)
        with mock.patch("gregale_sandbox_e2b.chunks._ATTEMPTS", 1), mock.patch.object(FakeSandbox, "_index", lambda s, p: s.store.update({r.hash: b"evil" for r in ch.chunk_file(p)[0]})):
            with self.assertRaisesRegex(ValueError, "did not arrive as sent"):
                Sandbox.connect(ID, **FakeSandbox(self.remote).opts()).sync(self.local, state_dir=self.state)
        self.assertEqual(os.listdir(self.local), [])

    def test_bulk_deletes_stop_the_sync(self) -> None:
        for i in range(20):
            put(self.local, f"src/f{i}", str(i))
        sb = Sandbox.connect(ID, **FakeSandbox(self.remote).opts())
        self.assertTrue(sb.sync(self.local, state_dir=self.state).applied)
        shutil.rmtree(os.path.join(self.remote, "src"))
        r = sb.sync(self.local, state_dir=self.state)
        self.assertFalse(r.applied)
        self.assertEqual([(h.side, h.lost) for h in r.held_deletes], [("pull", 20)])
        self.assertEqual(read(self.local, "src/f0"), "0")
        r = sb.sync(self.local, state_dir=self.state, allow_deletes=True)
        self.assertEqual((r.applied, r.pulled.deleted, r.held_deletes), (True, 20, []))
        self.assertFalse(os.path.exists(os.path.join(self.local, "src")))

    def test_a_push_whose_answer_was_lost_is_known(self) -> None:
        for name in ("a.txt", "b.txt", "c.txt"):
            put(self.local, name, "v1")
        sb = Sandbox.connect(ID, **FakeSandbox(self.remote).opts())
        self.assertTrue(sb.sync(self.local, state_dir=self.state).applied)
        put(self.local, "a.txt", "v2")
        put(self.local, "b.txt", "v2")
        os.remove(os.path.join(self.local, "c.txt"))
        push = sync_module._push

        def lose(*args: object) -> None:
            push(*args)
            raise SandboxException("the connection dropped")

        with mock.patch.object(sync_module, "_push", lose), self.assertRaises(SandboxException):
            sb.sync(self.local, state_dir=self.state)
        self.assertEqual(read(self.remote, "a.txt"), "v2")
        want = {"a.txt": "v3", "b.txt": "v1", "c.txt": "back"}
        for name, body in want.items():
            put(self.local, name, body)
        r = sb.sync(self.local, state_dir=self.state)
        self.assertEqual((r.applied, r.conflicts), (True, []))
        for name, body in want.items():
            self.assertEqual((read(self.local, name), read(self.remote, name)), (body, body))

    def test_a_push_that_lands_late_and_lost_directories(self) -> None:
        again = os.path.join(self.local, "again")
        put(self.local, "a.txt", "v1")
        os.mkdir(again)
        fake = FakeSandbox(self.remote)
        sb = Sandbox.connect(ID, **fake.opts())
        self.assertTrue(sb.sync(self.local, state_dir=self.state).applied)
        put(self.local, "a.txt", "v2")
        os.rmdir(again)
        push = sync_module._push

        def lose(*args: object) -> None:
            push(*args)
            raise SandboxException("the connection dropped")

        with mock.patch.object(sync_module, "_push", lose), self.assertRaises(SandboxException):
            sb.sync(self.local, state_dir=self.state)
        put(self.remote, "a.txt", "v1")  # as if it had not landed yet
        put(self.local, "a.txt", "v3")
        os.mkdir(again)
        fake.before_sync = lambda: put(self.remote, "a.txt", "v2")
        self.assertEqual([c.path for c in sb.sync(self.local, state_dir=self.state).conflicts], ["a.txt"])
        fake.before_sync = None
        self.assertTrue(sb.sync(self.local, state_dir=self.state).applied)
        self.assertEqual(read(self.remote, "a.txt"), "v3")
        self.assertTrue(os.path.isdir(again) and os.path.isdir(os.path.join(self.remote, "again")))

    def test_conflict_found_while_applying(self) -> None:
        put(self.local, "a.txt", "one")
        fake = FakeSandbox(self.remote)
        fake.before_sync = lambda: put(self.remote, "a.txt", "racing")
        sb = Sandbox.connect(ID, **fake.opts())
        r = sb.sync(self.local, state_dir=self.state, direction="push")
        self.assertFalse(r.applied)
        self.assertEqual(r.conflicts[0].path, "a.txt")
        self.assertEqual(read(self.remote, "a.txt"), "racing")
        record = w.load_base(w.base_path(self.state, ID, self.local, "."), ID, self.local, ".")
        assert record is not None
        self.assertEqual(record.base, {}, "nothing is agreed on after a conflict")
        self.assertTrue(issubclass(SyncConflictException, Exception))

    def test_merges_edits_on_different_lines_and_undoes_it(self) -> None:
        put(self.local, "a.txt", "a\nb\nc\nd\n")
        self.sync()
        put(self.local, "a.txt", "LOCAL\nb\nc\nd\n")
        put(self.remote, "a.txt", "a\nb\nc\nREMOTE\n")
        self.assertEqual([c.path for c in self.sync(merge=False).conflicts], ["a.txt"])
        self.assertEqual(self.sync(dry_run=True).merged, ["a.txt"])
        self.assertEqual(read(self.local, "a.txt"), "LOCAL\nb\nc\nd\n")
        r = self.sync()
        self.assertEqual((r.applied, r.merged, r.conflicts), (True, ["a.txt"], []))
        for side in (self.local, self.remote):
            self.assertEqual(read(side, "a.txt"), "LOCAL\nb\nc\nREMOTE\n")
        self.assertEqual(self.sync().planned, [])

        kept = kept_syncs(self.local, state_dir=self.state)
        self.assertEqual([(k.id, k.sandbox_id, k.replaced, k.deleted, k.paths) for k in kept], [(r.kept_as, ID, 1, 0, ["a.txt"])])
        u = undo_sync(self.local, from_id=r.kept_as, state_dir=self.state)
        self.assertEqual((u.applied, u.restored, u.from_id), (True, 1, r.kept_as))
        self.assertEqual(read(self.local, "a.txt"), "LOCAL\nb\nc\nd\n")
        # An undo can itself be undone.
        undo_sync(self.local, from_id=u.kept_as, state_dir=self.state)
        self.assertEqual(read(self.local, "a.txt"), "LOCAL\nb\nc\nREMOTE\n")

    def test_empty_directories_are_made_and_removed_on_both_sides(self) -> None:
        def has(root: str, d: str) -> bool:
            return os.path.exists(os.path.join(root, d))

        os.makedirs(os.path.join(self.local, "here/deep"))
        os.makedirs(os.path.join(self.remote, "there"))
        put(self.local, ".gitignore", "*.log\n")
        put(self.local, "logs/x.log", "x")
        r = self.sync()
        self.assertEqual([(o.side, o.op, o.path) for o in r.planned], [("push", "put", ".gitignore"), ("pull", "mkdir", "there"), ("push", "mkdir", "here/deep")])
        self.assertTrue(has(self.remote, "here/deep") and has(self.local, "there") and not has(self.remote, "logs"))
        self.assertEqual(self.sync().planned, [])

        # Removed on one side, removed on the other.
        shutil.rmtree(os.path.join(self.local, "here"))
        shutil.rmtree(os.path.join(self.remote, "there"))
        r = self.sync()
        self.assertEqual([(o.side, o.op, o.path) for o in r.planned], [("pull", "rmdir", "there"), ("push", "rmdir", "here/deep")])
        self.assertTrue(not has(self.remote, "here") and not has(self.local, "there") and has(self.local, "logs/x.log"))
        self.assertEqual(self.sync().planned, [])

        # A directory whose last file is deleted stays where it was left.
        put(self.local, "kept/f", "f")
        self.sync()
        os.remove(os.path.join(self.local, "kept/f"))
        self.sync()
        self.assertTrue(has(self.remote, "kept") and not has(self.remote, "kept/f"))

        # The sandbox directory does not exist yet.
        self.assertTrue(self.sync(to="fresh").applied)
        self.assertTrue(has(self.remote, "fresh/kept"))

    def test_a_session_from_before_empty_directories_is_sent_none(self) -> None:
        os.makedirs(os.path.join(self.local, "empty"))
        put(self.local, "a.txt", "a")
        for old in ("refused", "unknown"):
            for to in (f"{old}-there", f"{old}-fresh"):
                if to.endswith("there"):
                    os.makedirs(os.path.join(self.remote, to))
                r = self.sync(to=to, dirs=old)
                self.assertEqual((r.applied, [(o.op, o.path) for o in r.planned]), (True, [("put", "a.txt")]))
                self.assertFalse(os.path.exists(os.path.join(self.remote, to, "empty")))

    def test_directories_pass_through_no_link(self) -> None:
        outside = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, outside, True)
        os.makedirs(os.path.join(outside, "d"))
        os.symlink(outside, os.path.join(self.local, "link"))
        put(self.local, "file", "x")
        put(self.local, "full/f", "x")
        sd.apply_dirs(self.local, ["full", "link", "link/d"], ["link/new", "file", "file/under"])
        self.assertEqual(os.listdir(outside), ["d"])
        self.assertTrue(os.path.exists(os.path.join(self.local, "full/f")) and os.path.islink(os.path.join(self.local, "link")))
        with self.assertRaises(ValueError):
            sd.apply_dirs(self.local, ["../x"], [])

    def test_edits_of_one_line_stay_a_conflict(self) -> None:
        put(self.local, "a.txt", "a\nb\n")
        put(self.local, "good.txt", "1\n2\n3\n")
        self.sync()
        put(self.local, "a.txt", "L\nb\n")
        put(self.remote, "a.txt", "R\nb\n")
        put(self.local, "good.txt", "L\n2\n3\n")
        put(self.remote, "good.txt", "1\n2\nR\n")
        r = self.sync()
        self.assertEqual((r.applied, [c.path for c in r.conflicts], r.kept_as), (False, ["a.txt"], None))
        self.assertEqual(read(self.local, "good.txt"), "L\n2\n3\n")

    def test_undo_restores_deletes_with_their_mode_and_refuses_newer_edits(self) -> None:
        for p in ("keep.txt", "dir/a.txt", "dir/b.txt"):
            put(self.local, p, p)
        self.sync()
        os.chmod(os.path.join(self.local, "dir/a.txt"), 0o600)
        os.remove(os.path.join(self.remote, "dir/a.txt"))
        put(self.remote, "dir/b.txt", "new")
        r = self.sync()
        self.assertEqual((r.pulled.written, r.pulled.deleted), (1, 1))
        put(self.local, "dir/b.txt", "edited since")
        u = undo_sync(self.local, state_dir=self.state)
        self.assertEqual((u.applied, u.restored, [c.path for c in u.conflicts]), (False, 0, ["dir/b.txt"]))
        self.assertFalse(os.path.exists(os.path.join(self.local, "dir/a.txt")))
        u = undo_sync(self.local, path="dir/a.txt", state_dir=self.state)
        self.assertEqual((u.applied, u.restored), (True, 1))
        if w.KEEPS_EXEC:
            self.assertEqual(stat.S_IMODE(os.stat(os.path.join(self.local, "dir/a.txt")).st_mode), 0o600)
        undo_sync(self.local, from_id=r.kept_as, force=True, state_dir=self.state)
        self.assertEqual(read(self.local, "dir/b.txt"), "dir/b.txt")
        with self.assertRaisesRegex(ValueError, "no sync"):
            undo_sync(self.local, from_id="nope", state_dir=self.state)
        with self.assertRaisesRegex(ValueError, "kept nothing"):
            undo_sync(self.local, from_id=r.kept_as, path="other", state_dir=self.state)

    def test_many_files_are_kept_in_one_pack(self) -> None:
        for i in range(100):
            put(self.local, f"f{i}", f"{i}\n")
        self.sync()
        bases = os.path.splitext(w.base_path(self.state, ID, self.local, "."))[0] + ".bases"
        self.assertEqual(sorted(os.path.splitext(n)[1] for n in os.listdir(bases)), [".index", ".pack"])
        for i in (3, 4):
            put(self.local, f"f{i}", f"edit {i}\n")
        self.sync()
        store = Bases(w.base_path(self.state, ID, self.local, "."))
        self.assertEqual([store.get(sha(s)) for s in ("edit 3\n", "50\n", "3\n")], [b"edit 3\n", b"50\n", b"3\n"])
        self.assertEqual(len(os.listdir(bases)), 4)
        for i in range(80):
            put(self.local, f"f{i}", f"again {i}\n")
        self.sync()
        store = Bases(w.base_path(self.state, ID, self.local, "."))
        self.assertEqual([store.get(sha(s)) for s in ("again 3\n", "90\n", "50\n")], [b"again 3\n", b"90\n", None])
        self.assertEqual(sorted(os.path.splitext(n)[1] for n in os.listdir(bases)), [".index", ".pack"])

    def test_a_scan_reads_again_only_what_changed(self) -> None:
        put(self.local, "a.txt", "a")
        put(self.local, "b.txt", "b")
        read_again: List[str] = []

        def scan() -> List[w.Entry]:
            read_again.clear()
            cache = HashFile(self.state, self.local)
            real = cache.put
            cache.put = lambda rel, st, h: (read_again.append(rel), real(rel, st, h))[1]  # type: ignore[method-assign]
            found, _ = w.scan(self.local, w.Matcher([]), cache=cache)
            cache.save()
            return found

        # Files changed just now are not saved: a slow clock could hide a write.
        scan()
        scan()
        self.assertEqual(sorted(read_again), ["a.txt", "b.txt"])
        time.sleep(2.1)
        scan()
        first = scan()
        self.assertEqual(read_again, [])
        # Same size and mtime, but the inode's change time tells.
        put(self.local, "a.txt", "A")
        os.utime(os.path.join(self.local, "a.txt"), (1, 1))
        second = scan()
        self.assertEqual(read_again, ["a.txt"])
        self.assertNotEqual(first[0].hash, second[0].hash)

    def _until(self, what: str, cond: Callable[[], bool]) -> None:
        end = time.monotonic() + 10
        while not cond():
            if time.monotonic() > end:
                self.fail(f"timed out waiting for {what}")
            time.sleep(0.01)

    def _holds(self, root: str, rel: str, want: str) -> Callable[[], bool]:
        return lambda: os.path.exists(os.path.join(root, rel)) and read(root, rel) == want

    def test_watch_follows_both_sides_until_stopped(self) -> None:
        put(self.local, "a.txt", "a")
        put(self.local, ".gitignore", "out/\n")
        fake = FakeSandbox(self.remote)
        seen: List[List[str]] = []
        sb = Sandbox.connect(ID, **fake.opts())
        with sb.sync_watch(self.local, state_dir=self.state, poll=0.02, on_sync=lambda r: seen.append([f"{p.side} {p.op} {p.path}" for p in r.planned])) as watch:
            self.assertEqual(watch.first.pushed.written, 2)
            self._until("the sandbox watch", lambda: len(fake.watches) == 1)
            self.assertIn("path=.&recursive=true&passive=true&timeout_ms=0", fake.calls)
            put(self.local, "src/b.txt", "b")
            self._until("a local file there", self._holds(self.remote, "src/b.txt", "b"))
            put(self.remote, "c.txt", "c")
            fake.watches[0].emit("change", {"name": "c.txt", "type": "create"})
            self._until("the sandbox's file here", self._holds(self.local, "c.txt", "c"))
            os.remove(os.path.join(self.local, "a.txt"))
            self._until("a delete there", lambda: not os.path.exists(os.path.join(self.remote, "a.txt")))
            # Its own writes, and changes the sync ignores, start no sync.
            self._until("the last sync", lambda: len(seen) == 4)
            fake.calls.clear()
            fake.watches[0].emit("change", {"name": "out/x", "type": "write"})
            time.sleep(0.5)
            self.assertEqual(fake.calls, [])
        self.assertEqual(seen, [["push put .gitignore", "push put a.txt"], ["push put src/b.txt"], ["pull put c.txt"], ["push delete a.txt"]])
        self.assertFalse(watch.running)
        self.assertEqual((fake.watches, watch.error), ([], None))

    def test_watch_reports_a_conflict_goes_on_and_ends_with_the_session(self) -> None:
        put(self.local, "a.txt", "a")
        fake = FakeSandbox(self.remote)
        conflicts: List[List[str]] = []
        errors: List[Exception] = []

        async def run() -> Any:
            # The async twin's handlers may be coroutines.
            async def on_sync(r: Any) -> None:
                conflicts.append([c.path for c in r.conflicts])

            asb = await AsyncSandbox.connect(ID, **fake.opts())
            watch = await asb.sync_watch(self.local, state_dir=self.state, poll=0.02, merge=False, on_sync=on_sync, on_error=errors.append)

            async def until(what: str, cond: Callable[[], bool]) -> None:
                await asyncio.get_running_loop().run_in_executor(None, self._until, what, cond)

            await until("the sandbox watch", lambda: len(fake.watches) == 1)
            put(self.remote, "a.txt", "theirs")
            put(self.local, "a.txt", "ours")
            await until("the conflict", lambda: ["a.txt"] in conflicts)
            put(self.local, "a.txt", "theirs")
            put(self.local, "b.txt", "b")
            await until("the next change", self._holds(self.remote, "b.txt", "b"))
            fake.state = "closed"
            shutil.rmtree(self.remote)
            put(self.local, "c.txt", "c")
            await until("the end", lambda: not watch.running)
            await watch.stop()
            return watch.error

        self.assertIsNotNone(asyncio.run(run()))
        self.assertEqual(len(errors), 1)

    def test_subdirectory_bad_options_and_async(self) -> None:
        put(self.local, "x.txt", "x")
        os.mkdir(os.path.join(self.remote, "app"))
        fake = FakeSandbox(self.remote)
        sb = Sandbox.connect(ID, **fake.opts())
        r = sb.sync(self.local, state_dir=self.state, to="/workspace/app", direction="push")
        self.assertEqual(r.remote, "/workspace/app")
        self.assertEqual(read(self.remote, "app/x.txt"), "x")
        with self.assertRaisesRegex(ValueError, "workspace"):
            sb.sync(self.local, state_dir=self.state, to="/etc")
        with self.assertRaisesRegex(ValueError, "keep-both"):
            sb.sync(self.local, state_dir=self.state, direction="push", on_conflict="keep-both")

        async def run() -> Any:
            asb = await AsyncSandbox.connect(ID, **fake.opts())
            put(self.local, "y.txt", "y")
            return await asb.sync(self.local, state_dir=self.state, to="app", direction="push")

        r = asyncio.run(run())
        self.assertTrue(r.applied)
        self.assertEqual(read(self.remote, "app/y.txt"), "y")


if __name__ == "__main__":
    unittest.main()

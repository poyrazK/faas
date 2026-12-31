# adr: 20261225170000 — sandbox images in code: the Dockerfile a template
# renders, its content name (the same in the TypeScript client), and that a
# session builds it once and then reuses it.

from __future__ import annotations

import asyncio
import gzip
import io
import json
import os
import tarfile
import tempfile
import unittest
from typing import Any, Callable, Dict, List, Optional, Tuple
from urllib.parse import urlsplit

from gregale_sandbox_e2b import AsyncTemplate, InvalidArgumentException, SandboxException, Template
from gregale_sandbox_e2b.template import ensure_template


class _Response:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers: Dict[str, str] = {}
        self._body = io.BytesIO(json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read()

    def close(self) -> None:
        pass


def fake(answer: Callable[[str, str], Tuple[int, Any]]) -> Tuple[List[Tuple[str, str, Optional[bytes]]], Dict[str, Any]]:
    calls: List[Tuple[str, str, Optional[bytes]]] = []

    def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> _Response:
        path = urlsplit(url).path
        calls.append((method, path, body))
        return _Response(*answer(method, path))

    return calls, {"api_key": "key-1", "api_base": "https://api.gregale.test", "transport": transport}


class TemplateTest(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = tmp.name
        os.makedirs(os.path.join(self.dir, "app/node_modules"))
        for name, text in {"run.py": 'print("hi")\n', ".env": "TOKEN=secret\n", "node_modules/x.js": ""}.items():
            with open(os.path.join(self.dir, "app", name), "w", encoding="utf-8", newline="") as fh:
                fh.write(text)
        os.symlink("/etc/passwd", os.path.join(self.dir, "app/link"))

    def image(self) -> Template:
        return (
            Template(self.dir)
            .from_python_image("3.13")
            .set_envs({"GREETING": 'a "b" $c'})
            .set_user("app")
            .apt_install("ffmpeg")
            .pip_install(["pandas==2.3.0", "it's"])
            .copy("app", "/srv/app")
            .set_start_cmd("python /srv/app/run.py", "true")
        )

    def test_renders_steps_users_and_files(self) -> None:
        got = self.image().render()
        self.assertEqual([line.split(" ")[0] for line in got.dockerfile.splitlines()], ["FROM", "ENV", "USER", "RUN", "USER", "RUN", "COPY"])
        self.assertEqual([f.path for f in got.files], ["context/app/run.py"])
        # test/template.test.ts pins the same name.
        self.assertEqual(got.name, "img-d6b06aa8ab672cda725cee9f")
        self.assertNotEqual(self.image().run_cmd("true").render().name, got.name)

    def test_built_once_then_reused(self) -> None:
        state = {"built": False, "polls": 0}

        def answer(method: str, path: str) -> Tuple[int, Any]:
            if method == "PUT":
                return 201, {"app": "sbt-1"}
            if method == "POST":
                self.assertEqual(path, "/v1/apps/sbt-1/deployments")
                state["built"] = True
                return 202, {"id": "dep-1"}
            if not state["built"]:
                return 404, {"code": "sandbox_template_not_found"}
            state["polls"] += 1
            status = "live" if state["polls"] > 1 else "building"
            return 200, {"ready": status == "live", "build": {"id": "dep-1", "status": status}}

        calls, opts = fake(answer)
        name = ensure_template(self.image(), poll=0, **opts)
        upload = next(body for method, _, body in calls if method == "POST") or b""
        source = upload.split(b"application/gzip\r\n\r\n", 1)[1].rsplit(b"\r\n--gregale-", 1)[0]
        with tarfile.open(fileobj=io.BytesIO(gzip.decompress(source))) as tar:
            self.assertEqual(tar.getnames(), ["Dockerfile", "context/app/run.py"])
        self.assertEqual(ensure_template(self.image(), poll=0, **opts), name)
        self.assertEqual(sum(method == "POST" for method, _, _ in calls), 1)

    def test_first_use_takes_a_newer_build_of_the_same_content(self) -> None:
        state = {"built": 0, "polls": 0}

        def answer(method: str, path: str) -> Tuple[int, Any]:
            if method == "PUT":
                return 200, {"app": "sbt-1"}
            if method == "POST":
                state["built"] += 1
                return 202, {"id": "dep-1"}
            if not state["built"]:
                return 404, {"code": "sandbox_template_not_found"}
            state["polls"] += 1
            live = state["polls"] > 3
            return 200, {"ready": live, "build": {"id": "dep-2", "status": "live" if live else "building"}}

        _, opts = fake(answer)
        self.assertTrue(ensure_template(Template().apt_install("ffmpeg"), build_timeout=2, poll=0, **opts).startswith("img-"))
        with self.assertRaisesRegex(SandboxException, "dep-1 was replaced by a newer one, dep-2"):
            Template.build(Template(), "mine", poll=0, **opts)

    def test_limit_deletes_only_images_that_never_built(self) -> None:
        old = [
            {"name": "img-" + "a" * 24, "ready": False, "build": {"id": "1", "status": "failed"}},
            {"name": "img-" + "b" * 24, "ready": True, "build": {"id": "2", "status": "failed"}},
            {"name": "img-" + "c" * 24, "ready": False, "build": {"id": "3", "status": "building"}},
            {"name": "mine", "ready": False, "build": {"id": "4", "status": "failed"}},
        ]
        deleted = []
        built = []

        def answer(method: str, path: str) -> Tuple[int, Any]:
            name = path.rsplit("/", 1)[-1]
            if method == "PUT":
                return (201, {"app": "sbt-1"}) if deleted else (403, {"code": "agent_limit", "detail": "full"})
            if method == "POST":
                built.append(path)
                return 202, {"id": "dep-1"}
            if method == "DELETE":
                deleted.append(name)
                return 204, None
            if path == "/v1/sandbox-templates":
                return 200, {"items": old}
            known = next((t for t in old if t["name"] == name), None)
            if known:
                return 200, known
            return (200, {"ready": True}) if built else (404, {"code": "sandbox_template_not_found"})

        _, opts = fake(answer)
        ensure_template(Template().apt_install("ffmpeg"), poll=0, **opts)
        self.assertEqual(deleted, ["img-" + "a" * 24])

    def test_env_values_are_literal_unless_they_extend_themselves(self) -> None:
        got = Template().set_envs({"PATH": "/opt/bin:$PATH:${PATH}", "HOME": '$PATHX "$PATH"', "A": "$AB"}).to_dockerfile()
        self.assertEqual(got.splitlines()[1:], ['ENV PATH="/opt/bin:$PATH:${PATH}"', 'ENV HOME="\\$PATHX \\"\\$PATH\\""', 'ENV A="\\$AB"'])

    def test_failed_build_says_why(self) -> None:
        def answer(method: str, path: str) -> Tuple[int, Any]:
            if method == "PUT":
                return 200, {"app": "sbt-1"}
            if method == "POST":
                return 202, {"id": "dep-2"}
            return 200, {"ready": True, "build": {"id": "dep-2", "status": "failed", "error": "no such package"}}

        _, opts = fake(answer)
        with self.assertRaisesRegex(SandboxException, "no such package"):
            asyncio.run(AsyncTemplate.build(Template().apt_install("nope"), "mine", poll=0, **opts))

    def test_copy_refuses_outside_paths_and_patterns(self) -> None:
        for src in ("../x", "/etc/passwd", "*.py"):
            with self.assertRaises(InvalidArgumentException):
                Template().copy(src, "/x")
        with self.assertRaises(InvalidArgumentException):
            Template().from_image("a\nRUN id")

    def test_a_poll_that_fails_is_tried_again_and_a_refusal_is_not(self) -> None:
        def run(answers: List[Any]) -> Tuple[Any, int]:
            polls = 0

            def answer(method: str, path: str) -> Tuple[int, Any]:
                nonlocal polls
                if method == "PUT":
                    return 200, {"name": "mine", "app": "sbx-mine"}
                if method == "POST":
                    return 202, {"id": "dep-1"}
                now = answers[min(polls, len(answers) - 1)]
                polls += 1
                if now == "drop":
                    raise ConnectionResetError("connection reset")
                return now, {"name": "mine", "ready": True, "build": {"id": "dep-1", "status": "live"}} if now == 200 else {"status": now}

            _, opts = fake(answer)
            try:
                Template.build(Template(), "mine", poll=0, **opts)
            except Exception as err:  # noqa: BLE001 - the test compares it
                return type(err).__name__, polls
            return "live", polls

        self.assertEqual(run(["drop", 503, 429, 200]), ("live", 4))
        self.assertEqual(run([403]), ("SandboxException", 1))
        self.assertEqual(run(["drop"]), ("ConnectionResetError", 20))

    def test_copy_refuses_a_directory_with_nothing_to_copy(self) -> None:
        os.makedirs(os.path.join(self.dir, "empty/deeper"))
        os.makedirs(os.path.join(self.dir, "skipped"))
        with open(os.path.join(self.dir, "skipped/.env"), "w", encoding="utf-8") as fh:
            fh.write("TOKEN=secret\n")
        for name in ("empty", "skipped"):
            with self.assertRaisesRegex(InvalidArgumentException, "has no files to copy"):
                Template(self.dir).copy(name, "/app").render()
        self.assertEqual(len(Template(self.dir).copy("app", "/a").copy("app", "/b").render().files), 1)


if __name__ == "__main__":
    unittest.main()

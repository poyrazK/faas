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
            with open(os.path.join(self.dir, "app", name), "w", encoding="utf-8") as fh:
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


if __name__ == "__main__":
    unittest.main()

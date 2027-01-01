# adr: 20270102090000 §1 — tags name a template's builds: what a tagged build,
# an untagged one and a roll back each leave the plain name starting.

from __future__ import annotations

import asyncio
import io
import json
import unittest
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from gregale_sandbox_e2b import AsyncTemplate, InvalidArgumentException, Template
from gregale_sandbox_e2b.errors import NotFoundException

ROOT = "/v1/sandbox-templates/web"


def build_id(n: int) -> str:
    return f"0b0e6a1c-2f6a-4c8e-9d43-{n:012d}"


class _Response:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers: Dict[str, str] = {}
        self._body = io.BytesIO(json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read()

    def close(self) -> None:
        pass


class FakeTemplates:
    """One template, with the API's tag rules; a build is live at once."""

    def __init__(self) -> None:
        self.builds: List[str] = []
        self.tags: Dict[str, str] = {}
        self.log: List[str] = []

    def info(self) -> Dict[str, Any]:
        out: Dict[str, Any] = {"name": "web", "app": "sbt-1", "ready": bool(self.builds)}
        if self.builds:
            out["build"] = {"id": self.builds[-1], "status": "live"}
        if self.tags:
            out["tags"] = [{"tag": t, "build_id": b, "updated_at": "2027-01-02T00:00:00Z"} for t, b in sorted(self.tags.items())]
        return out

    def starts(self, version: str = "default") -> str:
        """What a session of the plain name, or of name:version, boots."""
        return self.tags.get(version) or (self.builds[-1] if version == "default" else "")

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> _Response:
        path = urlsplit(url).path
        if method == "POST":
            self.builds.append(build_id(len(self.builds) + 1))
            self.log.append("build")
            return _Response(202, {"id": self.builds[-1]})
        if path == ROOT + "/builds":
            return _Response(200, {"items": [{"id": b, "available": True, "tags": []} for b in reversed(self.builds)]})
        if path == ROOT:
            if method == "GET" and not self.builds:
                return _Response(404, {"code": "sandbox_template_not_found"})
            return _Response(200, self.info())
        tag = path.removeprefix(ROOT + "/tags/")
        self.log.append(f"{method} {tag}")
        if method == "DELETE":
            if self.tags.pop(tag, None) is None:
                return _Response(404, {"code": "sandbox_template_version_not_found"})
            return _Response(204, None)
        self.tags[tag] = json.loads(body or b"{}").get("build_id") or self.builds[-1]
        return _Response(200, {"tag": tag, "build_id": self.tags[tag]})


class TemplateVersionsTest(unittest.TestCase):
    def setUp(self) -> None:
        self.api = FakeTemplates()
        self.opts = {"api_key": "key-1", "api_base": "https://api.gregale.test", "transport": self.api}

    def build(self, name: str, **opts: Any) -> Dict[str, Any]:
        return Template.build(Template().from_image("alpine"), name, **opts, **self.opts)

    def test_tagged_builds_leave_the_plain_name(self) -> None:
        self.build("web")
        self.assertEqual(self.api.log, ["build"])
        info = self.build("web:v2", tags=["next"])
        # The plain name was kept before the build could go live.
        self.assertEqual(self.api.log[1:], ["PUT default", "build", "PUT v2", "PUT next"])
        self.assertEqual((self.api.starts(), self.api.starts("v2"), self.api.starts("next")), (build_id(1), build_id(2), build_id(2)))
        self.assertEqual([t["tag"] for t in info["tags"]], ["default", "next", "v2"])
        # A build without a tag is what the plain name starts again.
        self.build("web")
        self.assertEqual(self.api.starts(), build_id(3))
        self.assertNotIn("default", self.api.tags)
        self.assertEqual([b["id"] for b in Template.list_builds("web", **self.opts)], [build_id(3), build_id(2), build_id(1)])

    def test_first_build_may_be_tagged(self) -> None:
        self.build("web:v1")
        self.assertEqual(self.api.log, ["build", "PUT v1"])

    def test_assign_remove_and_get_tags(self) -> None:
        self.build("web:v1")
        self.build("web")
        self.assertEqual(Template.assign_tags("web:v1", "default", **self.opts), {"build_id": build_id(1), "tags": ["default"]})
        self.assertEqual(self.api.starts(), build_id(1))
        self.assertEqual(Template.assign_tags("web", ["prod", "stable"], **self.opts)["build_id"], build_id(1))
        self.assertEqual(Template.assign_tags("web:" + build_id(2), "prod", **self.opts)["build_id"], build_id(2))
        self.assertEqual({t["tag"]: t["build_id"] for t in Template.get_tags("web", **self.opts)},
                         {"default": build_id(1), "prod": build_id(2), "stable": build_id(1), "v1": build_id(1)})
        Template.remove_tags("web", ["prod", "gone"], **self.opts)
        self.assertNotIn("prod", self.api.tags)
        with self.assertRaises(NotFoundException):
            Template.assign_tags("web:v9", "prod", **self.opts)
        for tag in ("a b", "", ".x", build_id(1)):
            with self.assertRaises(InvalidArgumentException):
                Template.assign_tags("web", tag, **self.opts)

    def test_async(self) -> None:
        async def run() -> None:
            await AsyncTemplate.build(AsyncTemplate().from_image("alpine"), "web:v1", **self.opts)
            await AsyncTemplate.assign_tags("web:v1", "prod", **self.opts)
            self.assertEqual([t["tag"] for t in await AsyncTemplate.get_tags("web", **self.opts)], ["prod", "v1"])
            await AsyncTemplate.remove_tags("web", "prod", **self.opts)
            self.assertEqual(len(await AsyncTemplate.list_builds("web", **self.opts)), 1)

        asyncio.run(run())


if __name__ == "__main__":
    unittest.main()

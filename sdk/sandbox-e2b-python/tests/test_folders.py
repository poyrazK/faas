# adr: 20261225190000: a folder saved from one session and mounted in others.

from __future__ import annotations

import unittest
from typing import Any, Tuple

from gregale_sandbox_e2b import Sandbox

from test_storage import fake

ID = "11111111-2222-4333-8444-555555555555"
SNAP = "193cacae-17d5-41b7-a351-47e4a9d077cc"


def answers(mount: Tuple[int, Any]):
    def answer(method: str, path: str, body: Any) -> Tuple[int, Any]:
        if path.endswith("/workspace:persist"):
            return 201, {"snapshot_id": SNAP}
        if path.endswith("/folders"):
            return mount
        if method == "DELETE":
            return 204, None
        if path.endswith(":batch_create"):
            return 201, {"sandboxes": [{"id": ID, "state": "ready", "token": "tok", "token_expires_at": "2099-01-01T00:00:00Z"}]}
        return 200, {"id": ID, "state": "ready", "token": "tok", "token_expires_at": "2099-01-01T00:00:00Z"}

    return answer


class FoldersTest(unittest.TestCase):
    def test_save_and_mount(self) -> None:
        calls, opts = fake(answers((201, {"path": "/workspace/deps"})))
        sbx = Sandbox.create(folders={"/workspace/deps": SNAP}, **opts)
        mounts = [c[2] for c in calls if c[1] == f"/v1/sandboxes/{ID}/folders"]
        self.assertEqual(mounts, [{"snapshot_id": SNAP, "path": "/workspace/deps"}])
        self.assertNotIn("folders", calls[0][2])
        self.assertEqual(sbx.snapshot_folder("/workspace/deps").snapshot_id, SNAP)
        self.assertEqual(calls[-1][2], {"path": "/workspace/deps"})
        self.assertEqual(sbx.mount_folder(SNAP, "deps"), "/workspace/deps")

    def test_create_many_mounts_in_each(self) -> None:
        calls, opts = fake(answers((201, {"path": "/workspace/deps"})))
        Sandbox.create_many(1, folders={"deps": SNAP}, **opts)
        self.assertEqual(sum(c[1].endswith("/folders") for c in calls), 1)

    # adr: 20261224200000 amendment 2
    def test_create_many_names_the_batch(self) -> None:
        calls, opts = fake(answers((201, {})))
        Sandbox.create_many(2, name="eval", **opts)
        self.assertEqual(calls[0][2], {"preset": "codex", "name": "eval", "count": 2})

    def test_failed_mount_closes_the_session(self) -> None:
        calls, opts = fake(answers((409, {"code": "sandbox_directory_not_empty"})))
        with self.assertRaises(Exception):
            Sandbox.create(folders={"deps": SNAP}, **opts)
        self.assertEqual(calls[-1][0], "DELETE")


if __name__ == "__main__":
    unittest.main()

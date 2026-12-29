# adr: 20261027090013 §12 — E2B's AsyncSandbox runs on Gregale by changing the
# import: create/connect/list/kill as coroutines, commands in the foreground
# and background with sync or async output handlers that run on the caller's
# event loop, files (and file streams), concurrent calls on one session, and
# a cancelled create that closes the session it started.

from __future__ import annotations

import asyncio
import threading
import time
import unittest
from typing import List

from gregale_sandbox_e2b import AsyncCommandHandle, AsyncSandbox, CommandExitException, SandboxNotFoundException, SandboxQuery, SandboxState
from gregale_sandbox_e2b import commands as commands_module
from test_shim import API, ID, MISSING, FakeGregale


class AsyncSandboxTest(unittest.IsolatedAsyncioTestCase):
    def setUp(self) -> None:
        self.fake = FakeGregale()
        self.opts = {"api_key": "key-1", "api_base": API, "transport": self.fake}
        commands_module.POLL_S = 0
        time_sleep = time.sleep
        self.addCleanup(setattr, time, "sleep", time_sleep)
        time.sleep = lambda s: None  # the fake starts queued; skip the backoff

    async def test_create_connect_list_and_kill(self) -> None:
        sbx = await AsyncSandbox.create(timeout=60, **self.opts)
        self.assertEqual(sbx.sandbox_id, ID)
        self.assertEqual(self.fake.created["idle_timeout_s"], 60)
        again = await AsyncSandbox.connect(ID, **self.opts)
        self.assertEqual(again.get_host(8080), f"8080-{ID}.preview.test")
        page = AsyncSandbox.list(query=SandboxQuery(metadata={"team": "evals"}), **self.opts)
        items = await page.next_items()
        self.assertEqual([(i.sandbox_id, i.state) for i in items], [(ID, SandboxState.RUNNING)])
        self.assertFalse(page.has_next)
        self.assertEqual((await AsyncSandbox.get_info(ID, **self.opts)).template_id, "codex")
        await again.set_timeout(90)
        self.assertEqual(self.fake.patched, {"idle_timeout_s": 90})
        await AsyncSandbox.set_paused_retention(ID, 3600, **self.opts)
        self.assertEqual(self.fake.patched, {"paused_retention_s": 3600})
        self.assertTrue(await again.is_running())
        self.assertTrue(await again.kill())
        self.assertFalse(await AsyncSandbox.kill(ID, **self.opts))
        with self.assertRaises(SandboxNotFoundException):
            await AsyncSandbox.connect(MISSING, **self.opts)

    async def test_constructor_points_at_create(self) -> None:
        with self.assertRaisesRegex(TypeError, "AsyncSandbox.create"):
            AsyncSandbox()

    async def test_context_manager_closes_the_session(self) -> None:
        async with await AsyncSandbox.create(**self.opts) as sbx:
            await sbx.commands.run("true")
        self.assertEqual(self.fake.deleted, 1)

    async def test_foreground_handlers_run_on_the_loop_sync_or_async(self) -> None:
        sbx = await AsyncSandbox.create(**self.opts)
        loop_thread = threading.get_ident()
        seen: List[str] = []
        threads: List[int] = []

        async def on_stderr(data: str) -> None:
            await asyncio.sleep(0)
            threads.append(threading.get_ident())
            seen.append(f"e:{data}")

        def on_stdout(data: str) -> None:
            threads.append(threading.get_ident())
            seen.append(f"o:{data}")

        result = await sbx.commands.run("make", on_stdout=on_stdout, on_stderr=on_stderr)
        self.assertEqual(seen, ["o:line 1\n", "e:warn\n"])
        self.assertEqual(threads, [loop_thread, loop_thread])
        self.assertEqual(result.stdout, "line 1\n")
        with self.assertRaises(CommandExitException):
            await sbx.commands.run("false")

    async def test_background_commands_wait_iterate_and_kill(self) -> None:
        sbx = await AsyncSandbox.create(**self.opts)
        quick = await sbx.commands.run("echo hi", background=True)
        self.assertIsInstance(quick, AsyncCommandHandle)
        seen: List[str] = []

        async def on_stdout(data: str) -> None:
            seen.append(data)

        self.assertEqual((await quick.wait(on_stdout=on_stdout)).stdout, "serving\n")
        self.assertEqual(seen, ["serving\n"])
        server = await sbx.commands.run("npm run server", background=True)
        self.assertEqual(server.pid, 2)
        chunks = []
        async for stdout, _stderr, _pty in server:
            chunks.append(stdout)
            break
        self.assertEqual(chunks, ["serving\n"])
        self.assertEqual([p.pid for p in await sbx.commands.list()], [2])
        self.assertTrue(await server.kill())
        self.assertFalse(await sbx.commands.kill(99))

    async def test_files_and_streams(self) -> None:
        sbx = await AsyncSandbox.create(**self.opts)
        await asyncio.gather(sbx.files.write("notes/a.txt", "hello"), sbx.files.write("notes/b.txt", "world"))
        self.assertEqual(await sbx.files.read("notes/a.txt"), "hello")
        self.assertTrue(await sbx.files.exists("notes/b.txt"))
        stream = await sbx.files.read("notes/a.txt", format="stream")
        self.assertEqual(b"".join([chunk async for chunk in stream]), b"hello")

    async def test_concurrent_background_commands_get_distinct_pids(self) -> None:
        sbx = await AsyncSandbox.create(**self.opts)
        handles = await asyncio.gather(*(sbx.commands.run("npm run server", background=True) for _ in range(8)))
        self.assertEqual(sorted(h.pid for h in handles), list(range(1, 9)))

    async def test_a_persistent_session_pauses_and_forks(self) -> None:
        sbx = await AsyncSandbox.create(kind="persistent", **self.opts)
        self.assertTrue(await sbx.pause())
        again = await AsyncSandbox.connect(ID, **self.opts)
        forks = await again.fork(1)
        self.assertEqual([type(f) for f in forks], [AsyncSandbox])
        self.assertEqual(self.fake.fork_req["count"], 1)

    async def test_a_cancelled_create_closes_the_session_it_started(self) -> None:
        release = threading.Event()
        started = threading.Event()
        real = self.fake.__call__

        def slow(method, url, headers, body, timeout):  # noqa: ANN001
            if method == "POST" and url.endswith("/v1/sandboxes"):
                started.set()
                release.wait(5)
            return real(method, url, headers, body, timeout)

        opts = {**self.opts, "transport": slow}
        task = asyncio.ensure_future(AsyncSandbox.create(**opts))
        await asyncio.get_running_loop().run_in_executor(None, started.wait, 5)
        task.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await task
        release.set()
        deadline = time.monotonic() + 5
        while self.fake.deleted == 0 and time.monotonic() < deadline:
            await asyncio.sleep(0.01)
        self.assertEqual(self.fake.deleted, 1)


if __name__ == "__main__":
    unittest.main()

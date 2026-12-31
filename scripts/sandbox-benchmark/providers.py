"""The services the benchmark compares, each through its own Python SDK.

An adapter does what the vendor's documentation tells a customer to do, with
the vendor's defaults. The SDK is imported when the adapter is made, so one
missing SDK does not stop the others.
"""
import os
import threading
import time
from datetime import timedelta
from importlib import metadata

# A sandbox the benchmark fails to delete stops on its own after this long.
LIFETIME_SEC = 900
CREATE_TIMEOUT_SEC = 120
COMMAND_TIMEOUT_SEC = 60


class Gregale:
    name, package, key = "gregale", "gregale-sandbox-e2b", "GREGALE_API_KEY"
    settings = ()  # what else must be in the environment

    def __init__(self, memory_mb=None):
        from gregale_sandbox_e2b import Sandbox
        self.sdk, self.memory_mb = Sandbox, memory_mb

    def create(self, persistent=False):
        opts = {"ready_timeout": CREATE_TIMEOUT_SEC}
        if persistent:
            opts["kind"] = "persistent"  # has no lifetime of its own
        else:
            opts["lifetime"] = LIFETIME_SEC
        if self.memory_mb:
            opts["ram_mb"] = self.memory_mb
        return self.sdk.create(**opts)

    def run(self, box, command):
        return box.commands.run(command, timeout=COMMAND_TIMEOUT_SEC).stdout

    def pause(self, box):
        box.pause()
        return box

    def resume(self, box):
        return self.sdk.connect(box.sandbox_id)

    def delete(self, box):
        box.kill()

    def box_id(self, box):
        return box.sandbox_id


class E2B(Gregale):
    name, package, key = "e2b", "e2b", "E2B_API_KEY"

    def __init__(self, memory_mb=None):
        from e2b import Sandbox
        self.sdk, self.memory_mb = Sandbox, memory_mb

    def create(self, persistent=False):
        opts = {"memory_mb": self.memory_mb} if self.memory_mb else {}
        return self.sdk.create(timeout=LIFETIME_SEC, **opts)

    def resume(self, box):
        return self.sdk.connect(box.sandbox_id, timeout=LIFETIME_SEC)


class Daytona:
    name, package, key = "daytona", "daytona", "DAYTONA_API_KEY"
    settings = ()

    def __init__(self, memory_mb=None):
        import daytona
        from daytona.v2 import Resources
        self.client = daytona.Daytona().v2
        self.resources = Resources(memory_mib=memory_mb, memory_max_mib=memory_mb) if memory_mb else None

    def create(self, persistent=False):
        return self.client.create(persistent=persistent or None, resources=self.resources, wait_seconds=60,
                                  create_timeout_seconds=CREATE_TIMEOUT_SEC,
                                  lifecycle_policy={"timeout_seconds": LIFETIME_SEC, "on_timeout": "delete"})

    def run(self, box, command):
        return box.process.run(command, timeout=COMMAND_TIMEOUT_SEC).stdout

    def pause(self, box):
        box.pause(timeout=CREATE_TIMEOUT_SEC)
        return box

    def resume(self, box):
        box.resume(timeout=CREATE_TIMEOUT_SEC)
        return box

    def delete(self, box):
        box.delete()

    def box_id(self, box):
        return box.id


def within(seconds, call):
    """call()'s result, or TimeoutError. A call that is late goes on by itself."""
    done = {}

    def work():
        try:
            done["result"] = call()
        except BaseException as error:  # noqa: BLE001 - raised again below
            done["error"] = error

    thread = threading.Thread(target=work, daemon=True)
    thread.start()
    thread.join(seconds)
    if "error" in done:
        raise done["error"]
    if "result" not in done:
        raise TimeoutError(f"no answer within {seconds} s")
    return done["result"]


class Vercel:
    """A pause here is stop(): it saves the files, not the running processes.

    Its SDK waits for an answer without a limit, so every call gets one here.
    """
    name, package, key = "vercel", "vercel", "VERCEL_TOKEN"
    settings = ("VERCEL_TEAM_ID", "VERCEL_PROJECT_ID")

    def __init__(self, memory_mb=None):
        from vercel.sandbox import SandboxResources, sync
        self.sdk = sync
        self.resources = SandboxResources(memory=memory_mb) if memory_mb else None

    def create(self, persistent=False):
        # Persistent is its default, but then a sandbox that is not deleted
        # leaves a snapshot, which costs money for 30 days.
        opts = {"persistent": persistent}
        if persistent:
            opts["snapshot_expiration"] = timedelta(days=1)
        return within(CREATE_TIMEOUT_SEC, lambda: self.sdk.create_sandbox(
            execution_time_limit=LIFETIME_SEC, resources=self.resources, **opts))

    def run(self, box, command):
        done = within(COMMAND_TIMEOUT_SEC + 10, lambda: box.run_command(
            "sh", ["-c", command], kill_after=COMMAND_TIMEOUT_SEC, capture_output=True))
        return done.stdout.decode()

    def pause(self, box):
        """Returns once the files are saved, so that no saving counts as resume."""
        def stop():
            end = time.monotonic() + CREATE_TIMEOUT_SEC
            session = box.stop().current_session
            while session.status != "stopped":
                if session.status in ("failed", "aborted"):
                    raise RuntimeError(f"the pause ended as {session.status}")
                if time.monotonic() > end:
                    return  # within() has given up
                time.sleep(0.2)
                session.refresh()
        within(CREATE_TIMEOUT_SEC, stop)
        return box

    def resume(self, box):
        return within(CREATE_TIMEOUT_SEC, lambda: self.sdk.resume_sandbox(name=box.name))

    def delete(self, box):
        within(CREATE_TIMEOUT_SEC, lambda: box.destroy(delete_orphan_snapshots=True))

    def box_id(self, box):
        return box.name


PROVIDERS = {p.name: p for p in (Gregale, E2B, Daytona, Vercel)}


def missing(provider):
    """What must be set up before provider can run, or None."""
    unset = [k for k in (provider.key, *provider.settings) if not os.environ.get(k)]
    if unset:
        return f"set {' and '.join(unset)}"
    try:
        metadata.version(provider.package)
    except metadata.PackageNotFoundError:
        return f"install {provider.package}"
    return None

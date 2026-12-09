"""Run the repair harness against a disposable local FastAPI test source."""
import importlib.util
import json
import os
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

loader = importlib.util.spec_from_file_location("repair_runner", sys.argv[1])
runner = importlib.util.module_from_spec(loader)
loader.loader.exec_module(runner)
runner.WORKSPACE = Path(sys.argv[2])


def check_http(root, project, path, fixture, uid, temp):
    # The test creates both versions of the fixture itself. The production
    # function installs requirements and runs the workloads under separate UIDs.
    workdir = root / project
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    env = dict(os.environ, GREGALE_API_SANDBOX_SEED=json.dumps(fixture))
    command = [sys.executable, "-m", "uvicorn", "main:app",
               "--host", "127.0.0.1", "--port", str(port), "--log-level", "error"]
    with subprocess.Popen(command, cwd=workdir, env=env, stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL) as process:
        try:
            url = f"http://127.0.0.1:{port}{path}"
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline and process.poll() is None:
                try:
                    with urllib.request.urlopen(url, timeout=1) as response:
                        return response.status
                except urllib.error.HTTPError as error:
                    return error.code
                except urllib.error.URLError:
                    time.sleep(0.05)
            raise runner.CheckFailed("fastapi_start_failed")
        finally:
            if process.poll() is None:
                process.terminate()


runner.check_http = check_http
print(json.dumps(runner.validate(json.load(sys.stdin))))

"""Update just the joining ingress edge without overwriting other joins."""

import fcntl
import os
from pathlib import Path
import sys
import tempfile


def update(path, action, address, seed):
    if action not in {"add", "remove"}:
        raise ValueError(f"unsupported inventory operation: {action}")
    lock = path.with_name(path.name + ".lock")
    lock_fd = os.open(lock, os.O_CREAT | os.O_WRONLY, 0o600)
    with os.fdopen(lock_fd, "w") as lock_file:
        fcntl.flock(lock_file, fcntl.LOCK_EX)
        try:
            entries = [entry.strip() for entry in path.read_text().split(",")]
        except FileNotFoundError:
            if action == "remove":
                return
            # A control plane that has never published its cache inventory
            # needs a complete baseline. Before this join, it excluded us.
            entries = [entry for entry in seed.strip().split(",") if entry != address]

        if action == "add":
            if address in entries:
                return
            entries.append(address)
        elif address in entries:
            entries.remove(address)
        else:
            return

        fd, staging = tempfile.mkstemp(dir=path.parent, prefix=path.name + ".")
        try:
            with os.fdopen(fd, "w") as output:
                os.fchmod(output.fileno(), 0o644)
                output.write(",".join(entries) + "\n")
            os.replace(staging, path)
        finally:
            Path(staging).unlink(missing_ok=True)
        print("updated")


if __name__ == "__main__":
    file_path, operation, target = sys.argv[1:]
    update(Path(file_path), operation, target, sys.stdin.read())

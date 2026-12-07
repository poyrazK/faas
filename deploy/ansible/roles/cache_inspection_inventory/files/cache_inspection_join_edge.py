"""Publish ingress targets while retaining explicit withdrawals across converges."""

import fcntl
import json
import os
from pathlib import Path
import sys
import tempfile


def atomic_write(path, text, mode):
    fd, staging = tempfile.mkstemp(dir=path.parent, prefix=path.name + ".")
    try:
        with os.fdopen(fd, "w") as output:
            os.fchmod(output.fileno(), mode)
            output.write(text + "\n")
        os.replace(staging, path)
    finally:
        Path(staging).unlink(missing_ok=True)


def read_withdrawals(path):
    try:
        return set(json.loads(path.read_text()))
    except FileNotFoundError:
        return set()


def configured_targets(config, withdrawn):
    active = [address for host, address in config["compute"].items() if host not in withdrawn]
    return list(dict.fromkeys(config["fixed"] + active))


def update(path, action, host, address, config):
    if action not in {"add", "remove", "reconcile", "restore"}:
        raise ValueError(f"unsupported inventory operation: {action}")
    lock = path.with_name(path.name + ".lock")
    lock_fd = os.open(lock, os.O_CREAT | os.O_WRONLY, 0o600)
    with os.fdopen(lock_fd, "w") as lock_file:
        fcntl.flock(lock_file, fcntl.LOCK_EX)
        withdrawals_path = path.with_name(path.name + ".withdrawn")
        withdrawn = read_withdrawals(withdrawals_path)
        if action == "restore" and host not in withdrawn:
            return

        try:
            previous = path.read_text()
        except FileNotFoundError:
            previous = None

        changed = False
        if action == "reconcile":
            entries = configured_targets(config, withdrawn)
        else:
            if previous is None:
                entries = configured_targets(config, withdrawn | {host})
            else:
                entries = [entry.strip() for entry in previous.strip().split(",")]

            if action == "remove":
                # Commit the withdrawal before removing the endpoint. A
                # concurrent converge must not publish the fenced host again.
                if host not in withdrawn:
                    withdrawn.add(host)
                    atomic_write(withdrawals_path, json.dumps(sorted(withdrawn)), 0o600)
                    changed = True
                if address not in configured_targets(config, withdrawn):
                    entries = [entry for entry in entries if entry != address]
            elif address not in entries:
                entries.append(address)

        current = ",".join(entries)
        if previous is None or previous.strip() != current:
            atomic_write(path, current, 0o644)
            changed = True
        if action in {"add", "restore"} and host in withdrawn:
            # Restore the endpoint before admitting the host again.
            withdrawn.remove(host)
            atomic_write(withdrawals_path, json.dumps(sorted(withdrawn)), 0o600)
            changed = True
        if changed:
            print("updated")


if __name__ == "__main__":
    file_path, operation, edge, target = sys.argv[1:]
    update(Path(file_path), operation, edge, target, json.load(sys.stdin))

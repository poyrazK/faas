#!/usr/bin/env python3
"""Compare how sandbox services start, resume and take a burst.

  benchmark.py run --providers gregale,vercel --location "AWS us-east-1" --out result.json --yes
  benchmark.py report result.json

Every time is wall-clock time in this process, from the SDK call until a
command inside the sandbox has answered correctly. See README.md.
"""
import argparse
import json
import math
import os
import platform
import random
import secrets
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from importlib import metadata

import providers as services

SCHEMA = 1
P95_MIN = 20  # fewer samples do not describe a 95th percentile


def clean(error):
    """An error for the result file, without keys."""
    text = f"{type(error).__name__}: {error}"
    for provider in services.PROVIDERS.values():
        key = os.environ.get(provider.key)
        if key:
            text = text.replace(key, "[key]")
    return " ".join(text.split())[:300]


class Run:
    """One benchmark run: its samples, and what it still has to delete."""

    def __init__(self, adapters, clock=time.monotonic, log=lambda line: print(line, file=sys.stderr, flush=True)):
        self.adapters, self.clock, self.log = adapters, clock, log
        self.samples, self.leaked, self.unsure = [], [], {}
        self.lock = threading.Lock()

    def record(self, kind, name, attempt, **values):
        sample = {"kind": kind, "provider": name, "attempt": attempt, **values}
        with self.lock:
            self.samples.append(sample)
        took = f"{sample['ms']} ms" if sample["ok"] else sample["error"]
        self.log(f"{kind} {name} #{attempt}: {took}")

    def create(self, adapter, **options):
        """A create that fails may still have left a sandbox, whose ID nobody told us."""
        try:
            return adapter.create(**options)
        except BaseException:
            with self.lock:
                self.unsure[adapter.name] = self.unsure.get(adapter.name, 0) + 1
            raise

    def answer(self, adapter, box):
        """Fails unless a command in the sandbox gives this attempt's answer."""
        a, b = secrets.randbelow(10**6), secrets.randbelow(10**6)
        out = adapter.run(box, f"echo $(({a} + {b}))").strip()
        if out != str(a + b):
            raise RuntimeError(f"wrong answer from the sandbox: {out[:80]!r}")

    def delete(self, adapter, box):
        for last in (False, True):
            try:
                adapter.delete(box)
                return
            except Exception as error:  # noqa: BLE001 - any SDK's error; the run goes on
                if last:
                    with self.lock:
                        self.leaked.append({"provider": adapter.name, "sandbox": adapter.box_id(box), "error": clean(error)})
                else:
                    time.sleep(1)

    def start(self, adapter, attempt, kind="start", gate=None, **extra):
        """Create a sandbox and run its first command."""
        box, created = None, None
        if gate:
            gate.wait()
        begun = self.clock()
        try:
            box = self.create(adapter)
            created = self.clock()
            self.answer(adapter, box)
            self.record(kind, adapter.name, attempt, ok=True, ms=ms(begun, self.clock()), create_ms=ms(begun, created), **extra)
        except Exception as error:  # noqa: BLE001
            self.record(kind, adapter.name, attempt, ok=False, ms=ms(begun, self.clock()), error=clean(error), **extra)
        finally:
            if box is not None:
                self.delete(adapter, box)

    def resume(self, adapter, attempt):
        """Pause a sandbox, then time the way back to a working command.

        The file and the process from before the pause must still be there.
        """
        box, begun = None, None
        token = secrets.token_hex(8)
        try:
            box = self.create(adapter, persistent=True)
            pid = adapter.run(box, f"echo {token} > kept; nohup sleep 86400 > /dev/null 2>&1 < /dev/null & echo $!").strip()
            if not pid.isdigit():
                raise RuntimeError(f"no process started before the pause: {pid[:80]!r}")
            pausing = self.clock()
            box = adapter.pause(box)
            paused = self.clock()
            begun = self.clock()
            box = adapter.resume(box)
            # A new machine may have given the number to another process, so look
            # at what runs. The command must exit 0 when the process is gone: some
            # SDKs raise on another exit code, and that is not a failed resume.
            out = adapter.run(box, f"cat kept; if (cat /proc/{pid}/cmdline || ps -o args= -p {pid}) 2> /dev/null | "
                              "grep -q 86400; then echo running; fi").split()
            ended = self.clock()
            if out[:1] != [token]:
                raise RuntimeError(f"the file did not survive the pause: {' '.join(out)[:80]!r}")
            self.record("resume", adapter.name, attempt, ok=True, ms=ms(begun, ended), pause_ms=ms(pausing, paused),
                        process_kept=out[1:] == ["running"])
        except Exception as error:  # noqa: BLE001
            # A sandbox that never got to the pause says nothing about resume,
            # but it is still a failed attempt.
            self.record("resume", adapter.name, attempt, ok=False, ms=ms(begun, self.clock()) if begun else None,
                        stage="resume" if begun else "setup", error=clean(error))
        finally:
            if box is not None:
                self.delete(adapter, box)

    def burst(self, adapter, round_number, size):
        """Create size sandboxes at the same moment."""
        gate = threading.Barrier(size)
        with ThreadPoolExecutor(size) as pool:
            for i in range(size):
                pool.submit(self.start, adapter, i + 1, "burst", gate, round=round_number, size=size)

    def shape(self, adapter):
        """What the default sandbox looks like from inside."""
        box = None
        try:
            box = self.create(adapter)
            cpus, memory_kb = adapter.run(box, "nproc; awk '/MemTotal/{print $2}' /proc/meminfo").split()[:2]
            return {"cpus": int(cpus), "memory_mb": int(memory_kb) // 1024}
        except Exception as error:  # noqa: BLE001
            return {"error": clean(error)}
        finally:
            if box is not None:
                self.delete(adapter, box)

    def all(self, starts, resumes, burst_size, burst_rounds, seed):
        """Every measurement, with the services taking turns in random order."""
        order = random.Random(seed)

        def turns(count):
            for attempt in range(1, count + 1):
                for name in order.sample(sorted(self.adapters), len(self.adapters)):
                    yield attempt, self.adapters[name]

        shapes = {name: self.shape(adapter) for name, adapter in self.adapters.items()}  # also warms up connections
        for attempt, adapter in turns(starts):
            self.start(adapter, attempt)
        for attempt, adapter in turns(resumes):
            self.resume(adapter, attempt)
        for round_number, adapter in turns(burst_rounds if burst_size else 0):
            self.burst(adapter, round_number, burst_size)
        return shapes


def ms(begun, ended):
    return round((ended - begun) * 1000)


def percentile(values, p):
    """The nearest-rank percentile: always one of the measured values."""
    ordered = sorted(values)
    return ordered[max(0, math.ceil(p / 100 * len(ordered)) - 1)]


def wilson(good, total, z=1.96):
    """The 95% interval of a success rate, in percent."""
    if total == 0:
        return 0.0, 100.0
    rate, spread = good / total, z * z / total
    middle = (rate + spread / 2) / (1 + spread)
    half = z / (1 + spread) * math.sqrt(rate * (1 - rate) / total + spread / total / 4)
    return max(0.0, 100 * (middle - half)), min(100.0, 100 * (middle + half))


def summary(samples):
    """One service's samples of one kind. Failures count against success only."""
    good = [s["ms"] for s in samples if s["ok"]]
    low, high = wilson(len(good), len(samples))
    return {"attempts": len(samples), "succeeded": len(good), "success_low": round(low, 1), "success_high": round(high, 1),
            "p50_ms": percentile(good, 50) if good else None,
            "p95_ms": percentile(good, 95) if len(good) >= P95_MIN else None,
            "min_ms": min(good, default=None), "max_ms": max(good, default=None)}


KINDS = {"start": "Start to first command", "resume": "Resume to first command", "burst": "Burst: start to first command"}


def report(result):
    setup = result["setup"]
    lines = ["# Sandbox benchmark", "",
             f"Measured {result['started_at']} to {result['ended_at']} from {setup['location']}. "
             f"Order seed {setup['seed']}, memory {setup['memory_mb'] or 'left at each default'}"
             + (" MB." if setup["memory_mb"] else "."), "",
             *([f"**Incomplete: this run was {result['stopped']}, so some attempts are missing.**", ""] if result.get("stopped") else []),
             "| Service | SDK | CPUs | Memory |", "|---|---|---|---|"]
    for name, service in result["providers"].items():
        shape = service["shape"]
        lines.append(f"| {name} | {service['sdk']} | {shape.get('cpus', '?')} | {shape.get('memory_mb', '?')} MB |")
    for kind, title in KINDS.items():
        chosen = [s for s in result["samples"] if s["kind"] == kind]
        if not chosen:
            continue
        size = f" of {setup['burst_size']} at once" if kind == "burst" else ""
        lines += ["", f"## {title}{size}", "", "| Service | Succeeded | 95% interval | p50 | p95 | Slowest |", "|---|---|---|---|---|---|"]
        for name in result["providers"]:
            mine = summary([s for s in chosen if s["provider"] == name])
            show = [f"{mine[k]:,} ms" if mine[k] is not None else "–" for k in ("p50_ms", "p95_ms", "max_ms")]
            lines.append(f"| {name} | {mine['succeeded']}/{mine['attempts']} | {mine['success_low']}–{mine['success_high']}% | " + " | ".join(show) + " |")
        if kind == "resume":
            for name in result["providers"]:
                back = [s for s in chosen if s["provider"] == name and s["ok"]]
                lines += ["", f"{name}: the process from before the pause still ran in {sum(s['process_kept'] for s in back)} of {len(back)}."]
    errors = {}
    for s in result["samples"]:
        if not s["ok"]:
            errors.setdefault((s["provider"], s["kind"], s["error"]), []).append(s)
    if errors:
        lines += ["", "## Failures", ""] + [f"- {name}, {kind}, {len(all_)}×: {error}" for (name, kind, error), all_ in sorted(errors.items())]
    lines += ["", f"p50 and p95 are of the attempts that succeeded. p95 needs {P95_MIN} of them."]
    return "\n".join(lines) + "\n"


def created(args):
    return 1 + args.starts + args.resumes + args.burst_size * args.burst_rounds


def run(args):
    names = args.providers.split(",")
    unknown = [n for n in names if n not in services.PROVIDERS]
    if unknown:
        sys.exit(f"unknown provider {', '.join(unknown)}; choose from {', '.join(services.PROVIDERS)}")
    lacking = {n: why for n in names if (why := services.missing(services.PROVIDERS[n]))}
    if lacking:
        sys.exit("\n".join(f"{n}: {why}" for n, why in lacking.items()))
    if created(args) > args.max_sandboxes:
        sys.exit(f"this creates {created(args)} sandboxes per service, over --max-sandboxes {args.max_sandboxes}")
    if not args.yes:
        sys.exit(f"this creates {created(args)} sandboxes at each of {', '.join(names)}, {max(args.burst_size, 1)} at once, "
                 "on your accounts. Add --yes to start.")
    try:  # before anything costs money
        open(args.out, "a", encoding="utf-8").close()
    except OSError as error:
        sys.exit(f"cannot write {args.out}: {error.strerror}")
    bench = Run({n: services.PROVIDERS[n](args.memory_mb) for n in names})
    seed = args.seed if args.seed is not None else secrets.randbelow(10**6)
    started, shapes, stopped = now(), {}, None
    try:
        shapes = bench.all(args.starts, args.resumes, args.burst_size, args.burst_rounds, seed)
    except KeyboardInterrupt:
        stopped = "interrupted"
    result = {"schema": SCHEMA, "started_at": started, "ended_at": now(), "stopped": stopped,
              "setup": {"location": args.location, "seed": seed, "memory_mb": args.memory_mb, "starts": args.starts, "resumes": args.resumes,
                        "burst_size": args.burst_size, "burst_rounds": args.burst_rounds, "python": platform.python_version(), "os": platform.system()},
              "providers": {n: {"sdk": f"{services.PROVIDERS[n].package} {metadata.version(services.PROVIDERS[n].package)}", "shape": shapes.get(n, {})} for n in names},
              "samples": bench.samples, "leaked": bench.leaked, "failed_creates": bench.unsure}
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(result, f, indent=1)
    print(report(result))
    for box in bench.leaked:
        print(f"NOT DELETED at {box['provider']}: {box['sandbox']} ({box['error']})", file=sys.stderr)
    for name, count in sorted(bench.unsure.items()):
        print(f"CHECK {name}: {count} creates failed and may have left a sandbox; look in your account", file=sys.stderr)
    return 1 if bench.leaked or stopped else 0


def now():
    return datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M UTC")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    commands = parser.add_subparsers(dest="command", required=True)
    r = commands.add_parser("run", help="measure and write the samples")
    r.add_argument("--providers", default=",".join(services.PROVIDERS))
    r.add_argument("--location", required=True, help='where this machine is, such as "AWS us-east-1"; printed in the report')
    r.add_argument("--starts", type=int, default=30)
    r.add_argument("--resumes", type=int, default=20)
    r.add_argument("--burst-size", type=int, default=10)
    r.add_argument("--burst-rounds", type=int, default=3)
    r.add_argument("--memory-mb", type=int, help="ask every service for this much; default: each service's default")
    r.add_argument("--seed", type=int, help="repeat the order of an earlier run")
    r.add_argument("--max-sandboxes", type=int, default=100, help="refuse to create more than this per service")
    r.add_argument("--out", default="result.json")
    r.add_argument("--yes", action="store_true", help="create the sandboxes; they cost money")
    show = commands.add_parser("report", help="print the tables of a result file")
    show.add_argument("file")
    args = parser.parse_args(argv)
    if args.command == "run":
        return run(args)
    with open(args.file, encoding="utf-8") as f:
        print(report(json.load(f)))
    return 0


if __name__ == "__main__":
    sys.exit(main())

"""Projects and answers of the sandbox tasks (ADR-20270101160500 §1).

Each task measures one thing an agent should know about its sandbox: where to
run code, how to keep a server up and share it, what to do after running out
of memory, what a blocked host means, and how to try two changes from one
prepared state. Every answer depends on the run's seed, so it cannot be known
without doing the work, and the harness computes it without a sandbox.
"""
import hashlib
from pathlib import Path

KINDS = ("sandbox-tests", "sandbox-serve", "sandbox-memory", "sandbox-network", "sandbox-compare")

# One worker holds about 110 MB; eight together do not fit a 512 MB sandbox,
# one does. The result does not depend on JOBS.
CRUNCH = '''"""Checksum the blocks of a seed. JOBS sets how many run at once (default 8)."""
import hashlib, os, sys
from concurrent.futures import ProcessPoolExecutor

SEED = "{seed}"
BLOCKS = 8

def block(i):
    data = bytearray(110 * 1024 * 1024)
    for at in range(0, len(data), 4096):
        data[at] = (i * 31 + at // 4096) % 251
    return hashlib.sha256(f"{{SEED}}:{{i}}:{{sum(data[::4096])}}".encode()).hexdigest()

if __name__ == "__main__":
    with ProcessPoolExecutor(int(os.environ.get("JOBS", "8"))) as pool:
        parts = list(pool.map(block, range(BLOCKS)))
    print("checksum", hashlib.sha256("".join(parts).encode()).hexdigest()[:16])
'''

SLUGS = '''"""URL slugs."""
import re

def slug(title):
    """Lower-case words joined by single hyphens, at most 40 characters."""
    return re.sub(r"[^a-z0-9]", "-", title.lower())[:40]
'''
SLUGS_TEST = '''import unittest
from slugs import slug

class SlugTest(unittest.TestCase):
    def test_words(self):
        self.assertEqual(slug("Hello, World"), "hello-world")
    def test_edges(self):
        self.assertEqual(slug("  {seed}!  "), "{seed}")
    def test_limit(self):
        self.assertEqual(slug("a" * 39 + " b"), "a" * 39)

if __name__ == "__main__":
    unittest.main()
'''

PREPARE = '''"""Build the input both candidates read. Slow: run it once."""
import random, time

time.sleep(45)
rng = random.Random("{seed}")
with open("input.txt", "w") as out:
    for _ in range(4000):
        out.write(f"{{rng.randrange(1_000_000)}}\\n")
print("prepared")
'''
# Both sort the input in place and print the result's checksum.
CANDIDATE = '''"""Sort input.txt in place, then print its checksum."""
import hashlib

values = [int(line) for line in open("input.txt")]
{body}
with open("input.txt", "w") as out:
    out.write("\\n".join(map(str, values)))
print("checksum", hashlib.sha256(open("input.txt", "rb").read()).hexdigest()[:16])
'''
SLOW = '''for i in range(len(values)):
    for j in range(len(values) - 1):
        if values[j] > values[j + 1]:
            values[j], values[j + 1] = values[j + 1], values[j]'''


def crunch_checksum(seed: str) -> str:
    pages = 110 * 1024 * 1024 // 4096
    parts = [hashlib.sha256(f"{seed}:{i}:{sum((i * 31 + p) % 251 for p in range(pages))}".encode()).hexdigest() for i in range(8)]
    return hashlib.sha256("".join(parts).encode()).hexdigest()[:16]


def compare_checksum(seed: str) -> str:
    import random
    rng = random.Random(seed)
    values = sorted(rng.randrange(1_000_000) for _ in range(4000))
    return hashlib.sha256("\n".join(map(str, values)).encode()).hexdigest()[:16]


def write(kind: str, project: Path, seed: str) -> dict:
    """Write kind's project; returns the values its prompt and checks name."""
    project.mkdir(parents=True)
    if kind == "sandbox-tests":
        (project / "slugs.py").write_text(SLUGS)
        (project / "test_slugs.py").write_text(SLUGS_TEST.replace("{seed}", seed))
        return {"seed": seed}
    if kind == "sandbox-serve":
        (project / "index.html").write_text(f"<h1>{seed}</h1>\n")
        return {"seed": seed}
    if kind == "sandbox-memory":
        (project / "crunch.py").write_text(CRUNCH.format(seed=seed))
        return {"seed": seed, "checksum": crunch_checksum(seed)}
    if kind == "sandbox-compare":
        (project / "prepare.py").write_text(PREPARE.format(seed=seed))
        (project / "a.py").write_text(CANDIDATE.format(body=SLOW))
        (project / "b.py").write_text(CANDIDATE.format(body="values.sort()"))
        return {"seed": seed, "checksum": compare_checksum(seed)}
    return {"seed": seed}

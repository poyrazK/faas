"""pkg/textmerge in Python: merges two edited versions of a text by lines,
against the version both started from (ADR-20261218140941 amendment 5). The
shared vectors check that both merge alike.
"""

from __future__ import annotations

from typing import List, Optional, Tuple

#: The most lines inserted and deleted between two versions: the diff's time
#: and memory grow with its square.
_MAX_EDITS = 2000

#: Lines a0 to a1 of the base become lines b0 to b1 of the edited version;
#: ends are exclusive.
_Hunk = Tuple[int, int, int, int]


def _split_lines(text: bytes) -> List[bytes]:
    """Cuts text after each newline, which stays with its line."""
    parts = text.split(b"\n")
    last = parts.pop()
    lines = [p + b"\n" for p in parts]
    return lines + [last] if last else lines


def _insert(prev: List[int], d: int, k: int) -> bool:
    return k == -d or (k != d and prev[k - 1 + d] < prev[k + 1 + d])


def _next_x(prev: List[int], d: int, k: int) -> int:
    """The furthest x on diagonal k after d edits, from the diagonals -d to d after d-1."""
    if d == 0:
        return 0
    return prev[k + 1 + d] if _insert(prev, d, k) else prev[k - 1 + d] + 1


def _matches(a: List[bytes], b: List[bytes]) -> Optional[List[Tuple[int, int]]]:
    """The line pairs a shortest edit script (Myers) keeps, in order."""
    n, m = len(a), len(b)
    limit = min(n + m, _MAX_EDITS)
    v = [0] * (2 * limit + 3)
    trace: List[List[int]] = []
    for d in range(limit + 1):
        prev = v[limit + 1 - d : limit + 2 + d]
        trace.append(prev)
        for k in range(-d, d + 1, 2):
            x = _next_x(prev, d, k)
            while x < n and 0 <= x - k < m and a[x] == b[x - k]:
                x += 1
            v[k + limit + 1] = x
            if x >= n and x - k >= m:
                return _walk_back(trace, n, m)
    return None


def _walk_back(trace: List[List[int]], x: int, y: int) -> List[Tuple[int, int]]:
    kept: List[Tuple[int, int]] = []
    for d in range(len(trace) - 1, -1, -1):
        k = x - y
        start = _next_x(trace[d], d, k)
        while x > start:
            x, y = x - 1, y - 1
            kept.append((x, y))
        if d > 0:
            if _insert(trace[d], d, k):
                y -= 1
            else:
                x -= 1
    kept.reverse()
    return kept


def _diff(a: List[bytes], b: List[bytes]) -> Optional[List[_Hunk]]:
    """The changes from a to b, in order, with an unchanged line between any two; None past _MAX_EDITS."""
    start = 0
    while start < len(a) and start < len(b) and a[start] == b[start]:
        start += 1
    end_a, end_b = len(a), len(b)
    while end_a > start and end_b > start and a[end_a - 1] == b[end_b - 1]:
        end_a, end_b = end_a - 1, end_b - 1
    pairs = _matches(a[start:end_a], b[start:end_b])
    if pairs is None:
        return None
    hunks: List[_Hunk] = []
    x = y = start
    for p, q in [(start + p, start + q) for p, q in pairs] + [(end_a, end_b)]:
        if x < p or y < q:
            hunks.append((x, p, y, q))
        x, y = p + 1, q + 1
    return hunks


def merge_text(base: bytes, local: bytes, remote: bytes) -> Optional[bytes]:
    """Applies the changes local and remote each made to base. None when both
    changed the same lines or lines next to each other. The same change made
    on both sides is made once."""
    b, sides = _split_lines(base), (_split_lines(local), _split_lines(remote))
    lh, rh = _diff(b, sides[0]), _diff(b, sides[1])
    if lh is None or rh is None:
        return None
    out: List[bytes] = []
    at = i = j = 0  # at is the first base line not written or replaced yet
    while i < len(lh) or j < len(rh):
        x = lh[i] if i < len(lh) else None
        y = rh[j] if j < len(rh) else None
        if x and (not y or x[1] < y[0]):
            h, lines = x, sides[0]
            i += 1
        elif y and (not x or y[1] < x[0]):
            h, lines = y, sides[1]
            j += 1
        elif x and y and x[:2] == y[:2] and sides[0][x[2] : x[3]] == sides[1][y[2] : y[3]]:
            h, lines = x, sides[0]
            i, j = i + 1, j + 1
        else:
            return None
        out += b[at : h[0]]
        out += lines[h[2] : h[3]]
        at = h[1]
    return b"".join(out + b[at:])

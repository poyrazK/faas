"""Deprecated: import from ``gregale.flags``.

Feature flags entered beta (ADR-20261210122852 §3) and the runtime client moved
to ``gregale.flags``. This module forwards every name to it, with a
DeprecationWarning, for at least one release cycle after the beta release.
"""

from __future__ import annotations

import warnings
from typing import Any

from .. import flags as _flags


def __getattr__(name: str) -> Any:
    value = getattr(_flags, name)
    warnings.warn(
        f"gregale.preview.flags.{name} is deprecated; import it from gregale.flags",
        DeprecationWarning,
        stacklevel=2,
    )
    return value


def __dir__() -> list[str]:
    return sorted(set(dir(_flags)))

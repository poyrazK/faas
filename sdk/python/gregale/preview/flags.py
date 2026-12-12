"""Deprecated: import from ``gregale.flags``.

The runtime client moved to its stable import path, ``gregale.flags``
(ADR-20261210122852 §3). This module forwards every name to it, with a
DeprecationWarning, for at least one release cycle after flags reach beta.
"""

from __future__ import annotations

import warnings
from typing import Any

from .. import flags as _flags

# Star imports resolve each name through __getattr__, so they warn too.
__all__ = list(_flags.__all__)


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

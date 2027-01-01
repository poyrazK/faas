"""Deprecated: import from ``gregale.queue_consumer``.

The queue consumer moved to its stable import path, ``gregale.queue_consumer``
(ADR-20261224183000). This module forwards every name to it, with a
DeprecationWarning, for at least one release cycle after queues reach beta.
"""

from __future__ import annotations

import warnings
from typing import Any

from .. import queue_consumer as _queue_consumer

# Star imports resolve each name through __getattr__, so they warn too.
__all__ = list(_queue_consumer.__all__)


def __getattr__(name: str) -> Any:
    value = getattr(_queue_consumer, name)
    warnings.warn(
        f"gregale.preview.queue_consumer.{name} is deprecated; import it from gregale.queue_consumer",
        DeprecationWarning,
        stacklevel=2,
    )
    return value


def __dir__() -> list[str]:
    return sorted(set(dir(_queue_consumer)))

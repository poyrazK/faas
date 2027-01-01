"""The deprecated preview path stays the stable module's objects (ADR-20261224183000)."""

from __future__ import annotations

import warnings

import gregale.queue_consumer as stable
import pytest


def test_preview_module_forwards_with_a_deprecation_warning() -> None:
    with pytest.warns(DeprecationWarning, match="import it from gregale.queue_consumer"):
        from gregale.preview.queue_consumer import consume_queue
    assert consume_queue is stable.consume_queue


def test_stable_module_import_does_not_warn() -> None:
    with warnings.catch_warnings():
        warnings.simplefilter("error")
        from gregale.queue_consumer import consume_queue  # noqa: F401


def test_preview_star_import_binds_the_stable_names() -> None:
    namespace: dict[str, object] = {}
    with pytest.warns(DeprecationWarning):
        exec("from gregale.preview.queue_consumer import *", namespace)
    assert namespace["QueueConsumer"] is stable.QueueConsumer
    assert set(stable.__all__) <= set(namespace)

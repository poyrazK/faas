"""The deprecated preview paths stay the stable module's objects (ADR-20261210122852 §3)."""

from __future__ import annotations

import warnings

import pytest

import gregale.flags as stable


def test_preview_package_reexports_the_stable_objects() -> None:
    import gregale.preview as preview

    assert preview.GregaleFlags is stable.GregaleFlags
    assert preview.evaluate_flag is stable.evaluate_flag
    assert preview.GREGALE_FLAG_CONTEXT_HEADER == stable.GREGALE_FLAG_CONTEXT_HEADER


def test_preview_flags_module_forwards_with_a_deprecation_warning() -> None:
    with pytest.warns(DeprecationWarning, match="import it from gregale.flags"):
        from gregale.preview.flags import GregaleFlags
    assert GregaleFlags is stable.GregaleFlags


def test_stable_module_import_does_not_warn() -> None:
    with warnings.catch_warnings():
        warnings.simplefilter("error")
        from gregale.flags import GregaleFlags  # noqa: F401


def test_preview_flags_submodule_stays_an_attribute_without_warning() -> None:
    with warnings.catch_warnings():
        warnings.simplefilter("error")
        import gregale.preview as preview

        module = preview.flags
    with pytest.warns(DeprecationWarning):
        assert module.GregaleFlags is stable.GregaleFlags


def test_preview_flags_star_import_binds_the_stable_names() -> None:
    namespace: dict[str, object] = {}
    with pytest.warns(DeprecationWarning):
        exec("from gregale.preview.flags import *", namespace)
    assert namespace["GregaleFlags"] is stable.GregaleFlags
    assert set(stable.__all__) <= set(namespace)

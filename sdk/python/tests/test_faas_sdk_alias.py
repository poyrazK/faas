"""The deprecated ``faas_sdk`` import name resolves to the ``gregale`` modules."""

import importlib
import subprocess
import sys
import warnings


def test_alias_shares_module_objects():
    with warnings.catch_warnings():
        warnings.simplefilter("ignore", DeprecationWarning)
        import faas_sdk
        from faas_sdk import workflows as old_workflows
        from faas_sdk.preview import auth as old_auth
        import faas_sdk.release_context as old_rc

    import gregale
    import gregale.preview.auth
    import gregale.release_context
    import gregale.workflows

    assert faas_sdk is gregale
    assert old_workflows is gregale.workflows
    assert old_auth is gregale.preview.auth
    assert old_rc is gregale.release_context
    assert sys.modules["faas_sdk.release_context"] is gregale.release_context
    assert importlib.import_module("faas_sdk.errors") is importlib.import_module("gregale.errors")


def test_alias_warns_once_in_a_fresh_interpreter():
    code = (
        "import warnings\n"
        "warnings.simplefilter('error', DeprecationWarning)\n"
        "try:\n"
        "    import faas_sdk\n"
        "except DeprecationWarning as e:\n"
        "    print('warned', e)\n"
    )
    out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, check=True).stdout
    assert "import gregale instead" in out


def test_missing_submodule_still_raises():
    with warnings.catch_warnings():
        warnings.simplefilter("ignore", DeprecationWarning)
        import faas_sdk  # noqa: F401
    try:
        importlib.import_module("faas_sdk.no_such_module")
    except ModuleNotFoundError as e:
        assert "gregale.no_such_module" in str(e)
    else:  # pragma: no cover
        raise AssertionError("expected ModuleNotFoundError")

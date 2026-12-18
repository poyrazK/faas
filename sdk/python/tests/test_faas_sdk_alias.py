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
        assert "faas_sdk.no_such_module" in str(e)
    else:  # pragma: no cover
        raise AssertionError("expected ModuleNotFoundError")


def test_alias_keeps_the_real_spec():
    code = (
        "import warnings\n"
        "warnings.simplefilter('error')\n"
        "with warnings.catch_warnings():\n"
        "    warnings.simplefilter('ignore', DeprecationWarning)\n"
        "    import faas_sdk.workflows\n"
        "import gregale.workflows as w\n"
        "assert w.__spec__.name == 'gregale.workflows', w.__spec__.name\n"
        "assert w.__spec__.parent == w.__package__ == 'gregale'\n"
        "exec('from . import errors', vars(w))\n"
        "print('ok')\n"
    )
    out = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, check=True).stdout
    assert out.strip() == "ok"


def test_python_m_runs_the_gregale_module():
    run = subprocess.run(
        [sys.executable, "-W", "ignore::DeprecationWarning", "-m", "faas_sdk.job_types", "--help"],
        capture_output=True,
        text=True,
    )
    assert "get_code" not in run.stderr, run.stderr
    direct = subprocess.run(
        [sys.executable, "-m", "gregale.job_types", "--help"], capture_output=True, text=True
    )
    assert run.returncode == direct.returncode
    assert run.stdout == direct.stdout

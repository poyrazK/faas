"""ADR-20261023115741: `gregale` exposes generally available and beta
capabilities; `gregale.preview` adds the preview ones."""

import importlib.util

import gregale
import gregale.preview as preview


def test_default_package_leaves_preview_helpers_out() -> None:
    for name in ("FaaSClient", "verify_webhook", "ErrNotFound", "with_idempotency_key"):
        assert name in gregale.__all__, name
    for name in ("GregaleOperations", "insert_commit_event", "watch_execution"):
        assert name not in gregale.__all__, name
        assert name in preview.__all__, name
        assert getattr(preview, name)


def test_only_the_preview_client_runs_disposable_executions() -> None:
    assert not hasattr(gregale.FaaSClient, "run_execution")
    assert hasattr(preview.FaaSClient, "run_execution")
    assert issubclass(preview.FaaSClient, gregale.FaaSClient)


def test_generated_trees_split_by_maturity() -> None:
    assert importlib.util.find_spec("gregale.api.apps") is not None
    # Core realtime and queues are beta (ADR-20261123074615,
    # ADR-20261224183000), so they ship in gregale; email is still preview.
    assert importlib.util.find_spec("gregale.api.realtime") is not None
    assert importlib.util.find_spec("gregale.api.queues") is not None
    assert importlib.util.find_spec("gregale.api.email") is None
    assert importlib.util.find_spec("gregale.preview.api.email") is not None
    assert importlib.util.find_spec("gregale.preview.api.queues") is not None
    # Dead letters are beta and share the queues tag.
    assert importlib.util.find_spec("gregale.api.queues.list_dead_letter_events") is not None


def test_preview_shares_the_generator_types_and_clients() -> None:
    from gregale.client import Client
    from gregale.preview.client import Client as PreviewClient
    from gregale.preview.types import UNSET as preview_unset
    from gregale.types import UNSET

    assert preview_unset is UNSET
    assert PreviewClient is Client


def test_root_model_reexports_load_lazily() -> None:
    from gregale import OperationWorkflowBlocker
    from gregale.models.operation_workflow_blocker import OperationWorkflowBlocker as Direct

    assert OperationWorkflowBlocker is Direct
    assert preview.OperationWorkflowBlocker is Direct

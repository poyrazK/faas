from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.event_replay_backfill_item_response_state import (
    EventReplayBackfillItemResponseState,
    check_event_replay_backfill_item_response_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution import EventRecoveryExecution


T = TypeVar("T", bound="EventReplayBackfillItemResponse")


@_attrs_define
class EventReplayBackfillItemResponse:
    """Metadata-only outcome for one envelope included in a durable backfill."""

    event_source: str
    event_id: str
    event_type: str
    accepted_at: datetime.datetime
    state: EventReplayBackfillItemResponseState
    attempts: int
    retryable: bool
    updated_at: datetime.datetime
    invocation_id: UUID | Unset = UNSET
    """Exact invocation admitted by this release backfill."""
    replay_generation: int | Unset = UNSET
    """Generation captured at admission."""
    execution: EventRecoveryExecution | Unset = UNSET
    """Read-only observation of the exact admitted replay, workflow resume, or release recovery backfill
    invocation. Invocation mode prefers saved confirmed terminal results, retained with the recovery job. Workflow
    mode prefers saved terminal results for the admitted resume, then live retained run and resume evidence. Missing
    evidence without a saved result is unknown. Native failed/dead runs both report failed. Pending and running
    workflow states report queued and running; awaiting_event also reports running. Without a saved result, later
    native resumes report superseded with no completion time. Saved native results survive workflow-history pruning
    for the recovery job retention period; the first confirmed terminal result wins across later resumes. Omitted
    for routing recovery and items not admitted."""
    schema_version: str | Unset = UNSET
    failure_code: str | Unset = UNSET
    last_error: str | Unset = UNSET
    """Routing diagnostic clipped to at most 1024 UTF-8 bytes."""
    details_truncated: bool | Unset = UNSET
    """Whether the failure code or routing diagnostic was clipped."""
    receipt_url: str | Unset = UNSET
    """Account-authenticated receipt inspection; omitted after the original receipt expires."""
    attempt_history_url: str | Unset = UNSET
    """Handler attempt history for this consumer; omitted when retained delivery provenance or current app
    ownership is unavailable."""
    workflow_run_id: UUID | Unset = UNSET
    """Retained workflow run admitted for this item, when still present."""
    workflow_run_status: str | Unset = UNSET
    """Current state of the retained workflow run, when still present."""

    def to_dict(self) -> dict[str, Any]:
        event_source = self.event_source

        event_id = self.event_id

        event_type = self.event_type

        accepted_at = self.accepted_at.isoformat()

        state: str = self.state

        attempts = self.attempts

        retryable = self.retryable

        updated_at = self.updated_at.isoformat()

        invocation_id: str | Unset = UNSET
        if not isinstance(self.invocation_id, Unset):
            invocation_id = str(self.invocation_id)

        replay_generation = self.replay_generation

        execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.execution, Unset):
            execution = self.execution.to_dict()

        schema_version = self.schema_version

        failure_code = self.failure_code

        last_error = self.last_error

        details_truncated = self.details_truncated

        receipt_url = self.receipt_url

        attempt_history_url = self.attempt_history_url

        workflow_run_id: str | Unset = UNSET
        if not isinstance(self.workflow_run_id, Unset):
            workflow_run_id = str(self.workflow_run_id)

        workflow_run_status = self.workflow_run_status

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event_source": event_source,
                "event_id": event_id,
                "event_type": event_type,
                "accepted_at": accepted_at,
                "state": state,
                "attempts": attempts,
                "retryable": retryable,
                "updated_at": updated_at,
            }
        )
        if invocation_id is not UNSET:
            field_dict["invocation_id"] = invocation_id
        if replay_generation is not UNSET:
            field_dict["replay_generation"] = replay_generation
        if execution is not UNSET:
            field_dict["execution"] = execution
        if schema_version is not UNSET:
            field_dict["schema_version"] = schema_version
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if last_error is not UNSET:
            field_dict["last_error"] = last_error
        if details_truncated is not UNSET:
            field_dict["details_truncated"] = details_truncated
        if receipt_url is not UNSET:
            field_dict["receipt_url"] = receipt_url
        if attempt_history_url is not UNSET:
            field_dict["attempt_history_url"] = attempt_history_url
        if workflow_run_id is not UNSET:
            field_dict["workflow_run_id"] = workflow_run_id
        if workflow_run_status is not UNSET:
            field_dict["workflow_run_status"] = workflow_run_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution import EventRecoveryExecution

        d = dict(src_dict)
        event_source = d.pop("event_source")

        event_id = d.pop("event_id")

        event_type = d.pop("event_type")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        state = check_event_replay_backfill_item_response_state(d.pop("state"))

        attempts = d.pop("attempts")

        retryable = d.pop("retryable")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _invocation_id = d.pop("invocation_id", UNSET)
        invocation_id: UUID | Unset
        if isinstance(_invocation_id, Unset):
            invocation_id = UNSET
        else:
            invocation_id = UUID(_invocation_id)

        replay_generation = d.pop("replay_generation", UNSET)

        _execution = d.pop("execution", UNSET)
        execution: EventRecoveryExecution | Unset
        if isinstance(_execution, Unset):
            execution = UNSET
        else:
            execution = EventRecoveryExecution.from_dict(_execution)

        schema_version = d.pop("schema_version", UNSET)

        failure_code = d.pop("failure_code", UNSET)

        last_error = d.pop("last_error", UNSET)

        details_truncated = d.pop("details_truncated", UNSET)

        receipt_url = d.pop("receipt_url", UNSET)

        attempt_history_url = d.pop("attempt_history_url", UNSET)

        _workflow_run_id = d.pop("workflow_run_id", UNSET)
        workflow_run_id: UUID | Unset
        if isinstance(_workflow_run_id, Unset):
            workflow_run_id = UNSET
        else:
            workflow_run_id = UUID(_workflow_run_id)

        workflow_run_status = d.pop("workflow_run_status", UNSET)

        event_replay_backfill_item_response = cls(
            event_source=event_source,
            event_id=event_id,
            event_type=event_type,
            accepted_at=accepted_at,
            state=state,
            attempts=attempts,
            retryable=retryable,
            updated_at=updated_at,
            invocation_id=invocation_id,
            replay_generation=replay_generation,
            execution=execution,
            schema_version=schema_version,
            failure_code=failure_code,
            last_error=last_error,
            details_truncated=details_truncated,
            receipt_url=receipt_url,
            attempt_history_url=attempt_history_url,
            workflow_run_id=workflow_run_id,
            workflow_run_status=workflow_run_status,
        )

        return event_replay_backfill_item_response

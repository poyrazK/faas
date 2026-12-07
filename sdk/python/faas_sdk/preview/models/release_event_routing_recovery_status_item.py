from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_recovery_status_item_status import (
    ReleaseEventRoutingRecoveryStatusItemStatus,
    check_release_event_routing_recovery_status_item_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution import EventRecoveryExecution
    from ..models.release_event_routing_deferred_retry import ReleaseEventRoutingDeferredRetry
    from ..models.release_event_routing_recovery_retry_request import ReleaseEventRoutingRecoveryRetryRequest


T = TypeVar("T", bound="ReleaseEventRoutingRecoveryStatusItem")


@_attrs_define
class ReleaseEventRoutingRecoveryStatusItem:
    """Routing and handler progress for one delivery approved during incident recovery."""

    job_id: UUID
    event_source: str
    event_id: str
    accepted_at: datetime.datetime
    receipt_available: bool
    """Whether the exact original acceptance is still retained."""
    item_url: str
    """Relative URL for inspecting the approved receipt in its backfill job."""
    status: ReleaseEventRoutingRecoveryStatusItemStatus
    """Unknown means the item was enqueued and its handler outcome cannot be verified with retained evidence."""
    routing_state: str
    """Current backfill item routing state."""
    routing_attempts: int
    routing_reason: str | Unset = UNSET
    """Recorded routing failure code when available."""
    execution: EventRecoveryExecution | Unset = UNSET
    """Read-only observation of the exact admitted replay, workflow resume, or release recovery backfill
    invocation. Invocation mode prefers saved confirmed terminal results, retained with the recovery job. Workflow
    mode prefers saved terminal results for the admitted resume, then live retained run and resume evidence. Missing
    evidence without a saved result is unknown. Native failed/dead runs both report failed. Pending and running
    workflow states report queued and running; awaiting_event also reports running. Without a saved result, later
    native resumes report superseded with no completion time. Saved native results survive workflow-history pruning
    for the recovery job retention period; the first confirmed terminal result wins across later resumes. Omitted
    for routing recovery and items not admitted."""
    retry: ReleaseEventRoutingRecoveryRetryRequest | Unset = UNSET
    """Confirms a retry of eligible routing failures in the selected incident recovery job."""
    deferred_retry: ReleaseEventRoutingDeferredRetry | Unset = UNSET
    """Latest saved capacity-deferred retry for this approved item."""
    retry_batch_id: UUID | Unset = UNSET
    """An active retry batch for the current routing attempt."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        job_id = str(self.job_id)

        event_source = self.event_source

        event_id = self.event_id

        accepted_at = self.accepted_at.isoformat()

        receipt_available = self.receipt_available

        item_url = self.item_url

        status: str = self.status

        routing_state = self.routing_state

        routing_attempts = self.routing_attempts

        routing_reason = self.routing_reason

        execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.execution, Unset):
            execution = self.execution.to_dict()

        retry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retry, Unset):
            retry = self.retry.to_dict()

        deferred_retry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.deferred_retry, Unset):
            deferred_retry = self.deferred_retry.to_dict()

        retry_batch_id: str | Unset = UNSET
        if not isinstance(self.retry_batch_id, Unset):
            retry_batch_id = str(self.retry_batch_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "job_id": job_id,
                "event_source": event_source,
                "event_id": event_id,
                "accepted_at": accepted_at,
                "receipt_available": receipt_available,
                "item_url": item_url,
                "status": status,
                "routing_state": routing_state,
                "routing_attempts": routing_attempts,
            }
        )
        if routing_reason is not UNSET:
            field_dict["routing_reason"] = routing_reason
        if execution is not UNSET:
            field_dict["execution"] = execution
        if retry is not UNSET:
            field_dict["retry"] = retry
        if deferred_retry is not UNSET:
            field_dict["deferred_retry"] = deferred_retry
        if retry_batch_id is not UNSET:
            field_dict["retry_batch_id"] = retry_batch_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution import EventRecoveryExecution
        from ..models.release_event_routing_deferred_retry import ReleaseEventRoutingDeferredRetry
        from ..models.release_event_routing_recovery_retry_request import ReleaseEventRoutingRecoveryRetryRequest

        d = dict(src_dict)
        job_id = UUID(d.pop("job_id"))

        event_source = d.pop("event_source")

        event_id = d.pop("event_id")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        receipt_available = d.pop("receipt_available")

        item_url = d.pop("item_url")

        status = check_release_event_routing_recovery_status_item_status(d.pop("status"))

        routing_state = d.pop("routing_state")

        routing_attempts = d.pop("routing_attempts")

        routing_reason = d.pop("routing_reason", UNSET)

        _execution = d.pop("execution", UNSET)
        execution: EventRecoveryExecution | Unset
        if isinstance(_execution, Unset):
            execution = UNSET
        else:
            execution = EventRecoveryExecution.from_dict(_execution)

        _retry = d.pop("retry", UNSET)
        retry: ReleaseEventRoutingRecoveryRetryRequest | Unset
        if isinstance(_retry, Unset):
            retry = UNSET
        else:
            retry = ReleaseEventRoutingRecoveryRetryRequest.from_dict(_retry)

        _deferred_retry = d.pop("deferred_retry", UNSET)
        deferred_retry: ReleaseEventRoutingDeferredRetry | Unset
        if isinstance(_deferred_retry, Unset):
            deferred_retry = UNSET
        else:
            deferred_retry = ReleaseEventRoutingDeferredRetry.from_dict(_deferred_retry)

        _retry_batch_id = d.pop("retry_batch_id", UNSET)
        retry_batch_id: UUID | Unset
        if isinstance(_retry_batch_id, Unset):
            retry_batch_id = UNSET
        else:
            retry_batch_id = UUID(_retry_batch_id)

        release_event_routing_recovery_status_item = cls(
            job_id=job_id,
            event_source=event_source,
            event_id=event_id,
            accepted_at=accepted_at,
            receipt_available=receipt_available,
            item_url=item_url,
            status=status,
            routing_state=routing_state,
            routing_attempts=routing_attempts,
            routing_reason=routing_reason,
            execution=execution,
            retry=retry,
            deferred_retry=deferred_retry,
            retry_batch_id=retry_batch_id,
        )

        release_event_routing_recovery_status_item.additional_properties = d
        return release_event_routing_recovery_status_item

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties

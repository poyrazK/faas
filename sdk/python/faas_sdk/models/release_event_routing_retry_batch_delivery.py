from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_retry_batch_delivery_routing_state import (
    ReleaseEventRoutingRetryBatchDeliveryRoutingState,
    check_release_event_routing_retry_batch_delivery_routing_state,
)
from ..models.release_event_routing_retry_batch_delivery_status import (
    ReleaseEventRoutingRetryBatchDeliveryStatus,
    check_release_event_routing_retry_batch_delivery_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution import EventRecoveryExecution
    from ..models.release_event_routing_retry_batch_handler_replay import ReleaseEventRoutingRetryBatchHandlerReplay
    from ..models.release_event_routing_retry_batch_handler_request import ReleaseEventRoutingRetryBatchHandlerRequest


T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchDelivery")


@_attrs_define
class ReleaseEventRoutingRetryBatchDelivery:
    """Routing and subscriber outcome for the exact attempt queued by this batch. Present for queued retries."""

    status: ReleaseEventRoutingRetryBatchDeliveryStatus
    routing_generation: str | Unset = UNSET
    """Exact routing generation started by the batch."""
    routing_state: ReleaseEventRoutingRetryBatchDeliveryRoutingState | Unset = UNSET
    routing_reason: str | Unset = UNSET
    """Failure code recorded for the routing attempt in this batch generation."""
    execution: EventRecoveryExecution | Unset = UNSET
    """Read-only observation of the exact admitted replay, workflow resume, or release recovery backfill
    invocation. Invocation mode prefers saved confirmed terminal results, retained with the recovery job. Workflow
    mode prefers saved terminal results for the admitted resume, then live retained run and resume evidence. Missing
    evidence without a saved result is unknown. Native failed/dead runs both report failed. Pending and running
    workflow states report queued and running; awaiting_event also reports running. Without a saved result, later
    native resumes report superseded with no completion time. Saved native results survive workflow-history pruning
    for the recovery job retention period; the first confirmed terminal result wins across later resumes. Omitted
    for routing recovery and items not admitted."""
    handler_retry: ReleaseEventRoutingRetryBatchHandlerRequest | Unset = UNSET
    """Identifies the confirmed batch item whose terminal handler should be replayed."""
    handler_replay: ReleaseEventRoutingRetryBatchHandlerReplay | Unset = UNSET
    """A subscriber invocation identifier and its observed execution outcome."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        routing_generation = self.routing_generation

        routing_state: str | Unset = UNSET
        if not isinstance(self.routing_state, Unset):
            routing_state = self.routing_state

        routing_reason = self.routing_reason

        execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.execution, Unset):
            execution = self.execution.to_dict()

        handler_retry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.handler_retry, Unset):
            handler_retry = self.handler_retry.to_dict()

        handler_replay: dict[str, Any] | Unset = UNSET
        if not isinstance(self.handler_replay, Unset):
            handler_replay = self.handler_replay.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if routing_generation is not UNSET:
            field_dict["routing_generation"] = routing_generation
        if routing_state is not UNSET:
            field_dict["routing_state"] = routing_state
        if routing_reason is not UNSET:
            field_dict["routing_reason"] = routing_reason
        if execution is not UNSET:
            field_dict["execution"] = execution
        if handler_retry is not UNSET:
            field_dict["handler_retry"] = handler_retry
        if handler_replay is not UNSET:
            field_dict["handler_replay"] = handler_replay

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_recovery_execution import EventRecoveryExecution
        from ..models.release_event_routing_retry_batch_handler_replay import ReleaseEventRoutingRetryBatchHandlerReplay
        from ..models.release_event_routing_retry_batch_handler_request import (
            ReleaseEventRoutingRetryBatchHandlerRequest,
        )

        d = dict(src_dict)
        status = check_release_event_routing_retry_batch_delivery_status(d.pop("status"))

        routing_generation = d.pop("routing_generation", UNSET)

        _routing_state = d.pop("routing_state", UNSET)
        routing_state: ReleaseEventRoutingRetryBatchDeliveryRoutingState | Unset
        if isinstance(_routing_state, Unset):
            routing_state = UNSET
        else:
            routing_state = check_release_event_routing_retry_batch_delivery_routing_state(_routing_state)

        routing_reason = d.pop("routing_reason", UNSET)

        _execution = d.pop("execution", UNSET)
        execution: EventRecoveryExecution | Unset
        if isinstance(_execution, Unset):
            execution = UNSET
        else:
            execution = EventRecoveryExecution.from_dict(_execution)

        _handler_retry = d.pop("handler_retry", UNSET)
        handler_retry: ReleaseEventRoutingRetryBatchHandlerRequest | Unset
        if isinstance(_handler_retry, Unset):
            handler_retry = UNSET
        else:
            handler_retry = ReleaseEventRoutingRetryBatchHandlerRequest.from_dict(_handler_retry)

        _handler_replay = d.pop("handler_replay", UNSET)
        handler_replay: ReleaseEventRoutingRetryBatchHandlerReplay | Unset
        if isinstance(_handler_replay, Unset):
            handler_replay = UNSET
        else:
            handler_replay = ReleaseEventRoutingRetryBatchHandlerReplay.from_dict(_handler_replay)

        release_event_routing_retry_batch_delivery = cls(
            status=status,
            routing_generation=routing_generation,
            routing_state=routing_state,
            routing_reason=routing_reason,
            execution=execution,
            handler_retry=handler_retry,
            handler_replay=handler_replay,
        )

        release_event_routing_retry_batch_delivery.additional_properties = d
        return release_event_routing_retry_batch_delivery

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

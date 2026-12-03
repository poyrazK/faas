from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, Self, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.event_recovery_execution import EventRecoveryExecution


T = TypeVar("T", bound="ReleaseEventRoutingReceiptRecovery")


@_attrs_define
class ReleaseEventRoutingReceiptRecovery:
    """Current routing and handler evidence for the backfill item that recovered the watched acceptance."""

    job_id: UUID
    item_url: str
    """ Metadata endpoint filtered to the exact backfill item. """
    routing_state: str
    """ Current routing state of the backfill item. """
    routing_attempts: int
    failure_code: str | Unset = UNSET
    execution: EventRecoveryExecution | Unset = UNSET
    """ Read-only observation of the exact admitted replay, workflow resume, or release recovery backfill
    invocation. Invocation mode prefers saved confirmed terminal results, retained with the recovery job. Workflow
    mode prefers saved terminal results for the admitted resume, then live retained run and resume evidence. Missing
    evidence without a saved result is unknown. Native failed/dead runs both report failed. Pending and running
    workflow states report queued and running; awaiting_event also reports running. Without a saved result, later
    native resumes report superseded with no completion time. Saved native results survive workflow-history pruning
    for the recovery job retention period; the first confirmed terminal result wins across later resumes. Omitted
    for routing recovery and items not admitted. """
    invocation_url: str | Unset = UNSET
    """ Link to the exact retained handler invocation when the caller has access. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        job_id = str(self.job_id)

        item_url = self.item_url

        routing_state = self.routing_state

        routing_attempts = self.routing_attempts

        failure_code = self.failure_code

        execution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.execution, Unset):
            execution = self.execution.to_dict()

        invocation_url = self.invocation_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "job_id": job_id,
                "item_url": item_url,
                "routing_state": routing_state,
                "routing_attempts": routing_attempts,
            }
        )
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if execution is not UNSET:
            field_dict["execution"] = execution
        if invocation_url is not UNSET:
            field_dict["invocation_url"] = invocation_url

        return field_dict

    @classmethod
    def from_dict(cls, src_dict: Mapping[str, Any]) -> Self:
        from ..models.event_recovery_execution import EventRecoveryExecution

        d = dict(src_dict)
        job_id = UUID(d.pop("job_id"))

        item_url = d.pop("item_url")

        routing_state = d.pop("routing_state")

        routing_attempts = d.pop("routing_attempts")

        failure_code = d.pop("failure_code", UNSET)

        _execution = d.pop("execution", UNSET)
        execution: EventRecoveryExecution | Unset
        if isinstance(_execution, Unset):
            execution = UNSET
        else:
            execution = EventRecoveryExecution.from_dict(_execution)

        invocation_url = d.pop("invocation_url", UNSET)

        release_event_routing_receipt_recovery = cls(
            job_id=job_id,
            item_url=item_url,
            routing_state=routing_state,
            routing_attempts=routing_attempts,
            failure_code=failure_code,
            execution=execution,
            invocation_url=invocation_url,
        )

        release_event_routing_receipt_recovery.additional_properties = d
        return release_event_routing_receipt_recovery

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

from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingRetryHandlerFinishedItem")


@_attrs_define
class ReleaseEventRoutingRetryHandlerFinishedItem:
    """The exact batch item that linked the replay to the original subscriber invocation."""

    position: int
    """One-based position of the replayed handler's item in the original routing batch."""
    job_id: UUID
    acceptance_id: str
    accepted_at: datetime.datetime
    routing_generation: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        position = self.position

        job_id = str(self.job_id)

        acceptance_id = self.acceptance_id

        accepted_at = self.accepted_at.isoformat()

        routing_generation = self.routing_generation

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "position": position,
                "job_id": job_id,
                "acceptance_id": acceptance_id,
                "accepted_at": accepted_at,
                "routing_generation": routing_generation,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        position = d.pop("position")

        job_id = UUID(d.pop("job_id"))

        acceptance_id = d.pop("acceptance_id")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        routing_generation = d.pop("routing_generation")

        release_event_routing_retry_handler_finished_item = cls(
            position=position,
            job_id=job_id,
            acceptance_id=acceptance_id,
            accepted_at=accepted_at,
            routing_generation=routing_generation,
        )

        release_event_routing_retry_handler_finished_item.additional_properties = d
        return release_event_routing_retry_handler_finished_item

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

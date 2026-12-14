from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchCancellation")


@_attrs_define
class ReleaseEventRoutingRetryBatchCancellation:
    """The result of a request to stop pending work in a routing retry batch."""

    actor_account_id: UUID
    cancelled_at: datetime.datetime
    cancelled_count: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        actor_account_id = str(self.actor_account_id)

        cancelled_at = self.cancelled_at.isoformat()

        cancelled_count = self.cancelled_count

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "actor_account_id": actor_account_id,
                "cancelled_at": cancelled_at,
                "cancelled_count": cancelled_count,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        actor_account_id = UUID(d.pop("actor_account_id"))

        cancelled_at = datetime.datetime.fromisoformat(d.pop("cancelled_at"))

        cancelled_count = d.pop("cancelled_count")

        release_event_routing_retry_batch_cancellation = cls(
            actor_account_id=actor_account_id,
            cancelled_at=cancelled_at,
            cancelled_count=cancelled_count,
        )

        release_event_routing_retry_batch_cancellation.additional_properties = d
        return release_event_routing_retry_batch_cancellation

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

from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingRetryBatchHandlerRequest")


@_attrs_define
class ReleaseEventRoutingRetryBatchHandlerRequest:
    """Identifies the confirmed batch item whose terminal handler should be replayed."""

    position: int
    """One-based position of the item in the batch."""
    expected_accepted_at: datetime.datetime
    """Exact acceptance timestamp from the batch result."""
    expected_routing_generation: str
    expected_invocation_id: UUID
    expected_invocation_created_at: datetime.datetime
    expected_replay_generation: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        position = self.position

        expected_accepted_at = self.expected_accepted_at.isoformat()

        expected_routing_generation = self.expected_routing_generation

        expected_invocation_id = str(self.expected_invocation_id)

        expected_invocation_created_at = self.expected_invocation_created_at.isoformat()

        expected_replay_generation = self.expected_replay_generation

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "position": position,
                "expected_accepted_at": expected_accepted_at,
                "expected_routing_generation": expected_routing_generation,
                "expected_invocation_id": expected_invocation_id,
                "expected_invocation_created_at": expected_invocation_created_at,
                "expected_replay_generation": expected_replay_generation,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        position = d.pop("position")

        expected_accepted_at = datetime.datetime.fromisoformat(d.pop("expected_accepted_at"))

        expected_routing_generation = d.pop("expected_routing_generation")

        expected_invocation_id = UUID(d.pop("expected_invocation_id"))

        expected_invocation_created_at = datetime.datetime.fromisoformat(d.pop("expected_invocation_created_at"))

        expected_replay_generation = d.pop("expected_replay_generation")

        release_event_routing_retry_batch_handler_request = cls(
            position=position,
            expected_accepted_at=expected_accepted_at,
            expected_routing_generation=expected_routing_generation,
            expected_invocation_id=expected_invocation_id,
            expected_invocation_created_at=expected_invocation_created_at,
            expected_replay_generation=expected_replay_generation,
        )

        release_event_routing_retry_batch_handler_request.additional_properties = d
        return release_event_routing_retry_batch_handler_request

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

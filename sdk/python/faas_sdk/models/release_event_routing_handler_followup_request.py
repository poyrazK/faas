from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingHandlerFollowupRequest")


@_attrs_define
class ReleaseEventRoutingHandlerFollowupRequest:
    """Approves the exact handler replays in a retained follow-up preview."""

    idempotency_key: UUID
    """Unique request key scoped to the retry batch and actor."""
    target_window_id: UUID
    """Serving window from the follow-up preview."""
    positions: list[int]
    """Eligible batch positions explicitly chosen from the preview."""
    protect_receipts: bool | Unset = UNSET
    """Hold the selected receipts still retained at confirmation for up to 24 hours while their follow-up items
    wait to queue."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        idempotency_key = str(self.idempotency_key)

        target_window_id = str(self.target_window_id)

        positions = self.positions

        protect_receipts = self.protect_receipts

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "idempotency_key": idempotency_key,
                "target_window_id": target_window_id,
                "positions": positions,
            }
        )
        if protect_receipts is not UNSET:
            field_dict["protect_receipts"] = protect_receipts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        idempotency_key = UUID(d.pop("idempotency_key"))

        target_window_id = UUID(d.pop("target_window_id"))

        positions = cast(list[int], d.pop("positions"))

        protect_receipts = d.pop("protect_receipts", UNSET)

        release_event_routing_handler_followup_request = cls(
            idempotency_key=idempotency_key,
            target_window_id=target_window_id,
            positions=positions,
            protect_receipts=protect_receipts,
        )

        release_event_routing_handler_followup_request.additional_properties = d
        return release_event_routing_handler_followup_request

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

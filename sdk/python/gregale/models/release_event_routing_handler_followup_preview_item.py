from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_handler_followup_preview_item_reason import (
    ReleaseEventRoutingHandlerFollowupPreviewItemReason,
    check_release_event_routing_handler_followup_preview_item_reason,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingHandlerFollowupPreviewItem")


@_attrs_define
class ReleaseEventRoutingHandlerFollowupPreviewItem:
    """A handler failure verified against the release and receipt evidence for a follow-up."""

    position: int
    """One-based routing batch position."""
    eligible: bool
    replay_invocation_id: UUID | Unset = UNSET
    """Original replay recorded by the source selection."""
    reason: ReleaseEventRoutingHandlerFollowupPreviewItemReason | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        position = self.position

        eligible = self.eligible

        replay_invocation_id: str | Unset = UNSET
        if not isinstance(self.replay_invocation_id, Unset):
            replay_invocation_id = str(self.replay_invocation_id)

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "position": position,
                "eligible": eligible,
            }
        )
        if replay_invocation_id is not UNSET:
            field_dict["replay_invocation_id"] = replay_invocation_id
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        position = d.pop("position")

        eligible = d.pop("eligible")

        _replay_invocation_id = d.pop("replay_invocation_id", UNSET)
        replay_invocation_id: UUID | Unset
        if isinstance(_replay_invocation_id, Unset):
            replay_invocation_id = UNSET
        else:
            replay_invocation_id = UUID(_replay_invocation_id)

        _reason = d.pop("reason", UNSET)
        reason: ReleaseEventRoutingHandlerFollowupPreviewItemReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_release_event_routing_handler_followup_preview_item_reason(_reason)

        release_event_routing_handler_followup_preview_item = cls(
            position=position,
            eligible=eligible,
            replay_invocation_id=replay_invocation_id,
            reason=reason,
        )

        release_event_routing_handler_followup_preview_item.additional_properties = d
        return release_event_routing_handler_followup_preview_item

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

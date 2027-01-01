from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_notes_delivery_last_channel_state import (
    ReleaseNotesDeliveryLastChannelState,
    check_release_notes_delivery_last_channel_state,
)
from ..models.release_notes_delivery_last_state import (
    ReleaseNotesDeliveryLastState,
    check_release_notes_delivery_last_state,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseNotesDeliveryLast")


@_attrs_define
class ReleaseNotesDeliveryLast:
    """The newest release announced."""

    deployment_id: str
    state: ReleaseNotesDeliveryLastState
    revision: int | Unset = UNSET
    sent_at: datetime.datetime | Unset = UNSET
    channel_state: ReleaseNotesDeliveryLastChannelState | Unset = UNSET
    """Absent when no channel was told."""
    channel_error: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = self.deployment_id

        state: str = self.state

        revision = self.revision

        sent_at: str | Unset = UNSET
        if not isinstance(self.sent_at, Unset):
            sent_at = self.sent_at.isoformat()

        channel_state: str | Unset = UNSET
        if not isinstance(self.channel_state, Unset):
            channel_state = self.channel_state

        channel_error = self.channel_error

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "state": state,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if sent_at is not UNSET:
            field_dict["sent_at"] = sent_at
        if channel_state is not UNSET:
            field_dict["channel_state"] = channel_state
        if channel_error is not UNSET:
            field_dict["channel_error"] = channel_error

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = d.pop("deployment_id")

        state = check_release_notes_delivery_last_state(d.pop("state"))

        revision = d.pop("revision", UNSET)

        _sent_at = d.pop("sent_at", UNSET)
        sent_at: datetime.datetime | Unset
        if isinstance(_sent_at, Unset):
            sent_at = UNSET
        else:
            sent_at = datetime.datetime.fromisoformat(_sent_at)

        _channel_state = d.pop("channel_state", UNSET)
        channel_state: ReleaseNotesDeliveryLastChannelState | Unset
        if isinstance(_channel_state, Unset):
            channel_state = UNSET
        else:
            channel_state = check_release_notes_delivery_last_channel_state(_channel_state)

        channel_error = d.pop("channel_error", UNSET)

        release_notes_delivery_last = cls(
            deployment_id=deployment_id,
            state=state,
            revision=revision,
            sent_at=sent_at,
            channel_state=channel_state,
            channel_error=channel_error,
        )

        release_notes_delivery_last.additional_properties = d
        return release_notes_delivery_last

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

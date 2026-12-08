from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="AppRestartResponse")


@_attrs_define
class AppRestartResponse:
    """Correlation handle for an accepted app restart."""

    wake_id: UUID | Unset = UNSET
    """Wake id stamped on the replacement instance and wake timeline. Absent when not_running."""
    not_running: bool | Unset = UNSET
    """A restart scoped to one environment found nothing of it running, so nothing restarted; its next wake boots
    with the current configuration."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        wake_id: str | Unset = UNSET
        if not isinstance(self.wake_id, Unset):
            wake_id = str(self.wake_id)

        not_running = self.not_running

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if wake_id is not UNSET:
            field_dict["wake_id"] = wake_id
        if not_running is not UNSET:
            field_dict["not_running"] = not_running

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _wake_id = d.pop("wake_id", UNSET)
        wake_id: UUID | Unset
        if isinstance(_wake_id, Unset):
            wake_id = UNSET
        else:
            wake_id = UUID(_wake_id)

        not_running = d.pop("not_running", UNSET)

        app_restart_response = cls(
            wake_id=wake_id,
            not_running=not_running,
        )

        app_restart_response.additional_properties = d
        return app_restart_response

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

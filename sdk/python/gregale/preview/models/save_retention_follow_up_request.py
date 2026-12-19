from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SaveRetentionFollowUpRequest")


@_attrs_define
class SaveRetentionFollowUpRequest:
    """Save retention follow up request."""

    name: str
    follow_up_days: int | Unset = 14
    target_return_rate_bps: int | Unset = UNSET
    """Optional return rate target in basis points. Set this before the follow-up window ends."""
    notify_if_target_missed: bool | Unset = False
    """Opt in to a closeout notification when the target is missed. Requires a target and a source retention alert
    with a configured channel."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        follow_up_days = self.follow_up_days

        target_return_rate_bps = self.target_return_rate_bps

        notify_if_target_missed = self.notify_if_target_missed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
            }
        )
        if follow_up_days is not UNSET:
            field_dict["follow_up_days"] = follow_up_days
        if target_return_rate_bps is not UNSET:
            field_dict["target_return_rate_bps"] = target_return_rate_bps
        if notify_if_target_missed is not UNSET:
            field_dict["notify_if_target_missed"] = notify_if_target_missed

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        follow_up_days = d.pop("follow_up_days", UNSET)

        target_return_rate_bps = d.pop("target_return_rate_bps", UNSET)

        notify_if_target_missed = d.pop("notify_if_target_missed", UNSET)

        save_retention_follow_up_request = cls(
            name=name,
            follow_up_days=follow_up_days,
            target_return_rate_bps=target_return_rate_bps,
            notify_if_target_missed=notify_if_target_missed,
        )

        save_retention_follow_up_request.additional_properties = d
        return save_retention_follow_up_request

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

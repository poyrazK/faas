from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="SandboxDesktopRunHelp")


@_attrs_define
class SandboxDesktopRunHelp:
    """What a waiting run needs from a person."""

    reason: str
    asked_at: datetime.datetime
    watch: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        reason = self.reason

        asked_at = self.asked_at.isoformat()

        watch = self.watch

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "reason": reason,
                "asked_at": asked_at,
                "watch": watch,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        reason = d.pop("reason")

        asked_at = datetime.datetime.fromisoformat(d.pop("asked_at"))

        watch = d.pop("watch")

        sandbox_desktop_run_help = cls(
            reason=reason,
            asked_at=asked_at,
            watch=watch,
        )

        sandbox_desktop_run_help.additional_properties = d
        return sandbox_desktop_run_help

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

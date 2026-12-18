from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_pending_follow_up_code import (
    BackupSchedulePendingFollowUpCode,
    check_backup_schedule_pending_follow_up_code,
)

T = TypeVar("T", bound="BackupSchedulePendingFollowUp")


@_attrs_define
class BackupSchedulePendingFollowUp:
    """Exact read-only inspection for a pending reviewed backup."""

    code: BackupSchedulePendingFollowUpCode
    api_path: str
    command_args: list[str]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        api_path = self.api_path

        command_args = self.command_args

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "api_path": api_path,
                "command_args": command_args,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        code = check_backup_schedule_pending_follow_up_code(d.pop("code"))

        api_path = d.pop("api_path")

        command_args = cast(list[str], d.pop("command_args"))

        backup_schedule_pending_follow_up = cls(
            code=code,
            api_path=api_path,
            command_args=command_args,
        )

        backup_schedule_pending_follow_up.additional_properties = d
        return backup_schedule_pending_follow_up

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

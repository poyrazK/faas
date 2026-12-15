from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_first_run_follow_up_code import (
    BackupScheduleFirstRunFollowUpCode,
    check_backup_schedule_first_run_follow_up_code,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_first_run_window_args import BackupScheduleFirstRunWindowArgs


T = TypeVar("T", bound="BackupScheduleFirstRunFollowUp")


@_attrs_define
class BackupScheduleFirstRunFollowUp:
    """An exact command to inspect the outcome or preview a recovery action."""

    code: BackupScheduleFirstRunFollowUpCode
    command_args: list[str]
    mcp_tool: str | Unset = UNSET
    mcp_args: BackupScheduleFirstRunWindowArgs | Unset = UNSET
    """Scope and reviewed headroom for the earlier schedule preview."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        command_args = self.command_args

        mcp_tool = self.mcp_tool

        mcp_args: dict[str, Any] | Unset = UNSET
        if not isinstance(self.mcp_args, Unset):
            mcp_args = self.mcp_args.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "command_args": command_args,
            }
        )
        if mcp_tool is not UNSET:
            field_dict["mcp_tool"] = mcp_tool
        if mcp_args is not UNSET:
            field_dict["mcp_args"] = mcp_args

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.backup_schedule_first_run_window_args import BackupScheduleFirstRunWindowArgs

        d = dict(src_dict)
        code = check_backup_schedule_first_run_follow_up_code(d.pop("code"))

        command_args = cast(list[str], d.pop("command_args"))

        mcp_tool = d.pop("mcp_tool", UNSET)

        _mcp_args = d.pop("mcp_args", UNSET)
        mcp_args: BackupScheduleFirstRunWindowArgs | Unset
        if isinstance(_mcp_args, Unset):
            mcp_args = UNSET
        else:
            mcp_args = BackupScheduleFirstRunWindowArgs.from_dict(_mcp_args)

        backup_schedule_first_run_follow_up = cls(
            code=code,
            command_args=command_args,
            mcp_tool=mcp_tool,
            mcp_args=mcp_args,
        )

        backup_schedule_first_run_follow_up.additional_properties = d
        return backup_schedule_first_run_follow_up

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

from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.backup_schedule_recovery_next_step_code import (
    BackupScheduleRecoveryNextStepCode,
    check_backup_schedule_recovery_next_step_code,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.backup_schedule_recovery_next_step_args import BackupScheduleRecoveryNextStepArgs


T = TypeVar("T", bound="BackupScheduleRecoveryNextStep")


@_attrs_define
class BackupScheduleRecoveryNextStep:
    """A read for the exact reviewed backup schedule and its linked recovery."""

    code: BackupScheduleRecoveryNextStepCode
    api_path: str
    """GET path scoped to this project"""
    command_args: list[str]
    mcp_tool: str | Unset = UNSET
    mcp_args: BackupScheduleRecoveryNextStepArgs | Unset = UNSET
    """The API or MCP arguments for following up a reviewed first-run recovery."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        api_path = self.api_path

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
                "api_path": api_path,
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
        from ..models.backup_schedule_recovery_next_step_args import BackupScheduleRecoveryNextStepArgs

        d = dict(src_dict)
        code = check_backup_schedule_recovery_next_step_code(d.pop("code"))

        api_path = d.pop("api_path")

        command_args = cast(list[str], d.pop("command_args"))

        mcp_tool = d.pop("mcp_tool", UNSET)

        _mcp_args = d.pop("mcp_args", UNSET)
        mcp_args: BackupScheduleRecoveryNextStepArgs | Unset
        if isinstance(_mcp_args, Unset):
            mcp_args = UNSET
        else:
            mcp_args = BackupScheduleRecoveryNextStepArgs.from_dict(_mcp_args)

        backup_schedule_recovery_next_step = cls(
            code=code,
            api_path=api_path,
            command_args=command_args,
            mcp_tool=mcp_tool,
            mcp_args=mcp_args,
        )

        backup_schedule_recovery_next_step.additional_properties = d
        return backup_schedule_recovery_next_step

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

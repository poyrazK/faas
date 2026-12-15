from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_coverage_action_code import (
    ProjectEnvironmentBackupCoverageActionCode,
    check_project_environment_backup_coverage_action_code,
)
from ..models.project_environment_backup_coverage_action_mcp_tool import (
    ProjectEnvironmentBackupCoverageActionMcpTool,
    check_project_environment_backup_coverage_action_mcp_tool,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_batch_plan_args import ProjectEnvironmentBackupBatchPlanArgs


T = TypeVar("T", bound="ProjectEnvironmentBackupCoverageAction")


@_attrs_define
class ProjectEnvironmentBackupCoverageAction:
    """A read-only command or tool for examining an environment's backup coverage."""

    code: ProjectEnvironmentBackupCoverageActionCode
    command_args: list[str]
    mcp_tool: ProjectEnvironmentBackupCoverageActionMcpTool | Unset = UNSET
    mcp_args: ProjectEnvironmentBackupBatchPlanArgs | Unset = UNSET
    """The project and environment inputs used to inspect backup freshness."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        command_args = self.command_args

        mcp_tool: str | Unset = UNSET
        if not isinstance(self.mcp_tool, Unset):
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
        from ..models.project_environment_backup_batch_plan_args import ProjectEnvironmentBackupBatchPlanArgs

        d = dict(src_dict)
        code = check_project_environment_backup_coverage_action_code(d.pop("code"))

        command_args = cast(list[str], d.pop("command_args"))

        _mcp_tool = d.pop("mcp_tool", UNSET)
        mcp_tool: ProjectEnvironmentBackupCoverageActionMcpTool | Unset
        if isinstance(_mcp_tool, Unset):
            mcp_tool = UNSET
        else:
            mcp_tool = check_project_environment_backup_coverage_action_mcp_tool(_mcp_tool)

        _mcp_args = d.pop("mcp_args", UNSET)
        mcp_args: ProjectEnvironmentBackupBatchPlanArgs | Unset
        if isinstance(_mcp_args, Unset):
            mcp_args = UNSET
        else:
            mcp_args = ProjectEnvironmentBackupBatchPlanArgs.from_dict(_mcp_args)

        project_environment_backup_coverage_action = cls(
            code=code,
            command_args=command_args,
            mcp_tool=mcp_tool,
            mcp_args=mcp_args,
        )

        project_environment_backup_coverage_action.additional_properties = d
        return project_environment_backup_coverage_action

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

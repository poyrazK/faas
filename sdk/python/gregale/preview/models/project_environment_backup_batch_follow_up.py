from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_batch_follow_up_code import (
    ProjectEnvironmentBackupBatchFollowUpCode,
    check_project_environment_backup_batch_follow_up_code,
)
from ..models.project_environment_backup_batch_follow_up_mcp_tool import (
    ProjectEnvironmentBackupBatchFollowUpMcpTool,
    check_project_environment_backup_batch_follow_up_mcp_tool,
)

if TYPE_CHECKING:
    from ..models.project_environment_backup_batch_plan_args import ProjectEnvironmentBackupBatchPlanArgs


T = TypeVar("T", bound="ProjectEnvironmentBackupBatchFollowUp")


@_attrs_define
class ProjectEnvironmentBackupBatchFollowUp:
    """A scoped action to recheck backup freshness after the batch finishes."""

    code: ProjectEnvironmentBackupBatchFollowUpCode
    eligible_database_count: int
    command_args: list[str]
    mcp_tool: ProjectEnvironmentBackupBatchFollowUpMcpTool
    mcp_args: ProjectEnvironmentBackupBatchPlanArgs
    """The project and environment inputs used to inspect backup freshness."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        eligible_database_count = self.eligible_database_count

        command_args = self.command_args

        mcp_tool: str = self.mcp_tool

        mcp_args = self.mcp_args.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "code": code,
                "eligible_database_count": eligible_database_count,
                "command_args": command_args,
                "mcp_tool": mcp_tool,
                "mcp_args": mcp_args,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_batch_plan_args import ProjectEnvironmentBackupBatchPlanArgs

        d = dict(src_dict)
        code = check_project_environment_backup_batch_follow_up_code(d.pop("code"))

        eligible_database_count = d.pop("eligible_database_count")

        command_args = cast(list[str], d.pop("command_args"))

        mcp_tool = check_project_environment_backup_batch_follow_up_mcp_tool(d.pop("mcp_tool"))

        mcp_args = ProjectEnvironmentBackupBatchPlanArgs.from_dict(d.pop("mcp_args"))

        project_environment_backup_batch_follow_up = cls(
            code=code,
            eligible_database_count=eligible_database_count,
            command_args=command_args,
            mcp_tool=mcp_tool,
            mcp_args=mcp_args,
        )

        project_environment_backup_batch_follow_up.additional_properties = d
        return project_environment_backup_batch_follow_up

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

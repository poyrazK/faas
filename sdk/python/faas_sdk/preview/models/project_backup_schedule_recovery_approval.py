from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.start_managed_postgres_backup_refresh_request import StartManagedPostgresBackupRefreshRequest


T = TypeVar("T", bound="ProjectBackupScheduleRecoveryApproval")


@_attrs_define
class ProjectBackupScheduleRecoveryApproval:
    """The expected schedule and refresh identity required to apply a recovery preview."""

    operation_id: UUID
    """Keep this identifier when retrying the approved refresh."""
    api_path: str
    """POST path for the exact refresh operation."""
    request: StartManagedPostgresBackupRefreshRequest
    """The reviewed digest that authorizes a specific on-demand backup."""
    command_args: list[str]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = str(self.operation_id)

        api_path = self.api_path

        request = self.request.to_dict()

        command_args = self.command_args

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
                "api_path": api_path,
                "request": request,
                "command_args": command_args,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.start_managed_postgres_backup_refresh_request import StartManagedPostgresBackupRefreshRequest

        d = dict(src_dict)
        operation_id = UUID(d.pop("operation_id"))

        api_path = d.pop("api_path")

        request = StartManagedPostgresBackupRefreshRequest.from_dict(d.pop("request"))

        command_args = cast(list[str], d.pop("command_args"))

        project_backup_schedule_recovery_approval = cls(
            operation_id=operation_id,
            api_path=api_path,
            request=request,
            command_args=command_args,
        )

        project_backup_schedule_recovery_approval.additional_properties = d
        return project_backup_schedule_recovery_approval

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

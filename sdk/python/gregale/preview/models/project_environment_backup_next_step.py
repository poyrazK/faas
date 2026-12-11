from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_next_step_kind import (
    ProjectEnvironmentBackupNextStepKind,
    check_project_environment_backup_next_step_kind,
)
from ..models.project_environment_backup_next_step_retry_when import (
    ProjectEnvironmentBackupNextStepRetryWhen,
    check_project_environment_backup_next_step_retry_when,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
    from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectEnvironmentBackupNextStep")


@_attrs_define
class ProjectEnvironmentBackupNextStep:
    """A read-only follow-up for an environment backup finding."""

    kind: ProjectEnvironmentBackupNextStepKind
    reason_code: str
    instruction: str
    retry_when: ProjectEnvironmentBackupNextStepRetryWhen
    database_id: UUID
    bindings: list[ProjectPromotionRecoveryBinding]
    action: ManagedPostgresRecoveryAction
    """Read-only CLI follow-up scoped to the database and organization."""
    archive_id: UUID | Unset = UNSET
    run_id: UUID | Unset = UNSET
    failure_code: str | Unset = UNSET
    follow_up: ProjectEnvironmentBackupFollowUp | Unset = UNSET
    """A follow-up command or tool grounded in the reviewed backup results."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        reason_code = self.reason_code

        instruction = self.instruction

        retry_when: str = self.retry_when

        database_id = str(self.database_id)

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        action = self.action.to_dict()

        archive_id: str | Unset = UNSET
        if not isinstance(self.archive_id, Unset):
            archive_id = str(self.archive_id)

        run_id: str | Unset = UNSET
        if not isinstance(self.run_id, Unset):
            run_id = str(self.run_id)

        failure_code = self.failure_code

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "reason_code": reason_code,
                "instruction": instruction,
                "retry_when": retry_when,
                "database_id": database_id,
                "bindings": bindings,
                "action": action,
            }
        )
        if archive_id is not UNSET:
            field_dict["archive_id"] = archive_id
        if run_id is not UNSET:
            field_dict["run_id"] = run_id
        if failure_code is not UNSET:
            field_dict["failure_code"] = failure_code
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
        from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        kind = check_project_environment_backup_next_step_kind(d.pop("kind"))

        reason_code = d.pop("reason_code")

        instruction = d.pop("instruction")

        retry_when = check_project_environment_backup_next_step_retry_when(d.pop("retry_when"))

        database_id = UUID(d.pop("database_id"))

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        action = ManagedPostgresRecoveryAction.from_dict(d.pop("action"))

        _archive_id = d.pop("archive_id", UNSET)
        archive_id: UUID | Unset
        if isinstance(_archive_id, Unset):
            archive_id = UNSET
        else:
            archive_id = UUID(_archive_id)

        _run_id = d.pop("run_id", UNSET)
        run_id: UUID | Unset
        if isinstance(_run_id, Unset):
            run_id = UNSET
        else:
            run_id = UUID(_run_id)

        failure_code = d.pop("failure_code", UNSET)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ProjectEnvironmentBackupFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ProjectEnvironmentBackupFollowUp.from_dict(_follow_up)

        project_environment_backup_next_step = cls(
            kind=kind,
            reason_code=reason_code,
            instruction=instruction,
            retry_when=retry_when,
            database_id=database_id,
            bindings=bindings,
            action=action,
            archive_id=archive_id,
            run_id=run_id,
            failure_code=failure_code,
            follow_up=follow_up,
        )

        project_environment_backup_next_step.additional_properties = d
        return project_environment_backup_next_step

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

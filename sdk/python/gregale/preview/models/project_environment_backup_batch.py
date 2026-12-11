from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_batch_state import (
    ProjectEnvironmentBackupBatchState,
    check_project_environment_backup_batch_state,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_backup_batch_item import ProjectEnvironmentBackupBatchItem
    from ..models.project_environment_backup_batch_plan import ProjectEnvironmentBackupBatchPlan
    from ..models.project_environment_backup_batch_progress import ProjectEnvironmentBackupBatchProgress
    from ..models.project_environment_backup_check_response import ProjectEnvironmentBackupCheckResponse


T = TypeVar("T", bound="ProjectEnvironmentBackupBatch")


@_attrs_define
class ProjectEnvironmentBackupBatch:
    """The saved plan and progress receipt for a backup batch."""

    plan: ProjectEnvironmentBackupBatchPlan
    """The exact bound databases and schedule evidence reviewed for a refresh batch."""
    state: ProjectEnvironmentBackupBatchState
    created_at: datetime.datetime
    items: list[ProjectEnvironmentBackupBatchItem]
    code: str | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    backup_check: ProjectEnvironmentBackupCheckResponse | Unset = UNSET
    """Backup evidence and policy verdicts for an environment's live PostgreSQL bindings."""
    progress: ProjectEnvironmentBackupBatchProgress | Unset = UNSET
    """Aggregate deliverability and verification progress for the saved batch."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan = self.plan.to_dict()

        state: str = self.state

        created_at = self.created_at.isoformat()

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        code = self.code

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        backup_check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup_check, Unset):
            backup_check = self.backup_check.to_dict()

        progress: dict[str, Any] | Unset = UNSET
        if not isinstance(self.progress, Unset):
            progress = self.progress.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan": plan,
                "state": state,
                "created_at": created_at,
                "items": items,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if backup_check is not UNSET:
            field_dict["backup_check"] = backup_check
        if progress is not UNSET:
            field_dict["progress"] = progress

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_backup_batch_item import ProjectEnvironmentBackupBatchItem
        from ..models.project_environment_backup_batch_plan import ProjectEnvironmentBackupBatchPlan
        from ..models.project_environment_backup_batch_progress import ProjectEnvironmentBackupBatchProgress
        from ..models.project_environment_backup_check_response import ProjectEnvironmentBackupCheckResponse

        d = dict(src_dict)
        plan = ProjectEnvironmentBackupBatchPlan.from_dict(d.pop("plan"))

        state = check_project_environment_backup_batch_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectEnvironmentBackupBatchItem.from_dict(items_item_data)

            items.append(items_item)

        code = d.pop("code", UNSET)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _backup_check = d.pop("backup_check", UNSET)
        backup_check: ProjectEnvironmentBackupCheckResponse | Unset
        if isinstance(_backup_check, Unset):
            backup_check = UNSET
        else:
            backup_check = ProjectEnvironmentBackupCheckResponse.from_dict(_backup_check)

        _progress = d.pop("progress", UNSET)
        progress: ProjectEnvironmentBackupBatchProgress | Unset
        if isinstance(_progress, Unset):
            progress = UNSET
        else:
            progress = ProjectEnvironmentBackupBatchProgress.from_dict(_progress)

        project_environment_backup_batch = cls(
            plan=plan,
            state=state,
            created_at=created_at,
            items=items,
            code=code,
            finished_at=finished_at,
            backup_check=backup_check,
            progress=progress,
        )

        project_environment_backup_batch.additional_properties = d
        return project_environment_backup_batch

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

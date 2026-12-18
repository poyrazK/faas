from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_backup_batch_database_action import (
    ProjectEnvironmentBackupBatchDatabaseAction,
    check_project_environment_backup_batch_database_action,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_refresh_plan import ManagedPostgresBackupRefreshPlan
    from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp
    from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectEnvironmentBackupBatchDatabase")


@_attrs_define
class ProjectEnvironmentBackupBatchDatabase:
    """One reviewed database target and the bindings that associate it with the environment."""

    database_id: UUID
    action: ProjectEnvironmentBackupBatchDatabaseAction
    code: str
    """Reason for the selected action. For an at-risk refresh this is schedule_at_expiry or schedule_after_expiry."""
    bindings: list[ProjectPromotionRecoveryBinding]
    fresh_until: datetime.datetime | Unset = UNSET
    """Expiry of the current evidence for a selected at-risk refresh."""
    plan: ManagedPostgresBackupRefreshPlan | Unset = UNSET
    """A review of the schedule and destination that an on-demand backup would use."""
    refresh: ProjectEnvironmentBackupRefreshStatus | Unset = UNSET
    """The environment's latest refresh status for a dependent PostgreSQL database."""
    follow_up: ProjectEnvironmentBackupFollowUp | Unset = UNSET
    """A follow-up command or tool grounded in the reviewed backup results."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        action: str = self.action

        code = self.code

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        plan: dict[str, Any] | Unset = UNSET
        if not isinstance(self.plan, Unset):
            plan = self.plan.to_dict()

        refresh: dict[str, Any] | Unset = UNSET
        if not isinstance(self.refresh, Unset):
            refresh = self.refresh.to_dict()

        follow_up: dict[str, Any] | Unset = UNSET
        if not isinstance(self.follow_up, Unset):
            follow_up = self.follow_up.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "action": action,
                "code": code,
                "bindings": bindings,
            }
        )
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if plan is not UNSET:
            field_dict["plan"] = plan
        if refresh is not UNSET:
            field_dict["refresh"] = refresh
        if follow_up is not UNSET:
            field_dict["follow_up"] = follow_up

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_refresh_plan import ManagedPostgresBackupRefreshPlan
        from ..models.project_environment_backup_follow_up import ProjectEnvironmentBackupFollowUp
        from ..models.project_environment_backup_refresh_status import ProjectEnvironmentBackupRefreshStatus
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        action = check_project_environment_backup_batch_database_action(d.pop("action"))

        code = d.pop("code")

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        _plan = d.pop("plan", UNSET)
        plan: ManagedPostgresBackupRefreshPlan | Unset
        if isinstance(_plan, Unset):
            plan = UNSET
        else:
            plan = ManagedPostgresBackupRefreshPlan.from_dict(_plan)

        _refresh = d.pop("refresh", UNSET)
        refresh: ProjectEnvironmentBackupRefreshStatus | Unset
        if isinstance(_refresh, Unset):
            refresh = UNSET
        else:
            refresh = ProjectEnvironmentBackupRefreshStatus.from_dict(_refresh)

        _follow_up = d.pop("follow_up", UNSET)
        follow_up: ProjectEnvironmentBackupFollowUp | Unset
        if isinstance(_follow_up, Unset):
            follow_up = UNSET
        else:
            follow_up = ProjectEnvironmentBackupFollowUp.from_dict(_follow_up)

        project_environment_backup_batch_database = cls(
            database_id=database_id,
            action=action,
            code=code,
            bindings=bindings,
            fresh_until=fresh_until,
            plan=plan,
            refresh=refresh,
            follow_up=follow_up,
        )

        project_environment_backup_batch_database.additional_properties = d
        return project_environment_backup_batch_database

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

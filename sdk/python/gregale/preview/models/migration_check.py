from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.migration_check_policy import MigrationCheckPolicy, check_migration_check_policy
from ..models.migration_check_status import MigrationCheckStatus, check_migration_check_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.migration_risk import MigrationRisk


T = TypeVar("T", bound="MigrationCheck")


@_attrs_define
class MigrationCheck:
    """The new SQL migrations of a source and the risks found in them."""

    deployment_id: UUID
    status: MigrationCheckStatus
    migrations: int
    """SQL migrations in the source."""
    new_migrations: list[str]
    """Migrations the serving release did not have."""
    risks: list[MigrationRisk]
    unread: list[str]
    """New migrations that could not be read as PostgreSQL."""
    policy: MigrationCheckPolicy | Unset = UNSET
    """The app's migration_check when it was deployed."""
    baseline_deployment_id: UUID | Unset = UNSET
    """The release that was serving."""
    truncated: bool | Unset = UNSET
    """More new migrations or risks were found than are listed."""
    accepted: bool | Unset = UNSET
    """The deploy was told to go on with its risks."""
    note: str | Unset = UNSET
    """Why there is nothing to show."""
    checked_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        status: str = self.status

        migrations = self.migrations

        new_migrations = self.new_migrations

        risks = []
        for risks_item_data in self.risks:
            risks_item = risks_item_data.to_dict()
            risks.append(risks_item)

        unread = self.unread

        policy: str | Unset = UNSET
        if not isinstance(self.policy, Unset):
            policy = self.policy

        baseline_deployment_id: str | Unset = UNSET
        if not isinstance(self.baseline_deployment_id, Unset):
            baseline_deployment_id = str(self.baseline_deployment_id)

        truncated = self.truncated

        accepted = self.accepted

        note = self.note

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "status": status,
                "migrations": migrations,
                "new_migrations": new_migrations,
                "risks": risks,
                "unread": unread,
            }
        )
        if policy is not UNSET:
            field_dict["policy"] = policy
        if baseline_deployment_id is not UNSET:
            field_dict["baseline_deployment_id"] = baseline_deployment_id
        if truncated is not UNSET:
            field_dict["truncated"] = truncated
        if accepted is not UNSET:
            field_dict["accepted"] = accepted
        if note is not UNSET:
            field_dict["note"] = note
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.migration_risk import MigrationRisk

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        status = check_migration_check_status(d.pop("status"))

        migrations = d.pop("migrations")

        new_migrations = cast(list[str], d.pop("new_migrations"))

        risks = []
        _risks = d.pop("risks")
        for risks_item_data in _risks:
            risks_item = MigrationRisk.from_dict(risks_item_data)

            risks.append(risks_item)

        unread = cast(list[str], d.pop("unread"))

        _policy = d.pop("policy", UNSET)
        policy: MigrationCheckPolicy | Unset
        if isinstance(_policy, Unset):
            policy = UNSET
        else:
            policy = check_migration_check_policy(_policy)

        _baseline_deployment_id = d.pop("baseline_deployment_id", UNSET)
        baseline_deployment_id: UUID | Unset
        if isinstance(_baseline_deployment_id, Unset):
            baseline_deployment_id = UNSET
        else:
            baseline_deployment_id = UUID(_baseline_deployment_id)

        truncated = d.pop("truncated", UNSET)

        accepted = d.pop("accepted", UNSET)

        note = d.pop("note", UNSET)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        migration_check = cls(
            deployment_id=deployment_id,
            status=status,
            migrations=migrations,
            new_migrations=new_migrations,
            risks=risks,
            unread=unread,
            policy=policy,
            baseline_deployment_id=baseline_deployment_id,
            truncated=truncated,
            accepted=accepted,
            note=note,
            checked_at=checked_at,
        )

        migration_check.additional_properties = d
        return migration_check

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

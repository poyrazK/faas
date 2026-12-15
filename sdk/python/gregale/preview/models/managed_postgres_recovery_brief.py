from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
    from ..models.managed_postgres_recovery_item import ManagedPostgresRecoveryItem


T = TypeVar("T", bound="ManagedPostgresRecoveryBrief")


@_attrs_define
class ManagedPostgresRecoveryBrief:
    """The recovery verdict, timestamp and recommended read-only action for a database."""

    evaluated_at: datetime.datetime
    max_age_seconds: float
    database: ManagedPostgresRecoveryItem
    """A database recovery verdict with drill evidence, alerts and portable backup status."""
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """Read-only CLI follow-up scoped to the database and organization."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evaluated_at = self.evaluated_at.isoformat()

        max_age_seconds = self.max_age_seconds

        database = self.database.to_dict()

        action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evaluated_at": evaluated_at,
                "max_age_seconds": max_age_seconds,
                "database": database,
            }
        )
        if action is not UNSET:
            field_dict["action"] = action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
        from ..models.managed_postgres_recovery_item import ManagedPostgresRecoveryItem

        d = dict(src_dict)
        evaluated_at = datetime.datetime.fromisoformat(d.pop("evaluated_at"))

        max_age_seconds = d.pop("max_age_seconds")

        database = ManagedPostgresRecoveryItem.from_dict(d.pop("database"))

        _action = d.pop("action", UNSET)
        action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = ManagedPostgresRecoveryAction.from_dict(_action)

        managed_postgres_recovery_brief = cls(
            evaluated_at=evaluated_at,
            max_age_seconds=max_age_seconds,
            database=database,
            action=action,
        )

        managed_postgres_recovery_brief.additional_properties = d
        return managed_postgres_recovery_brief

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

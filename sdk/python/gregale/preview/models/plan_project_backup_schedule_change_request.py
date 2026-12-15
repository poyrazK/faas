from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PlanProjectBackupScheduleChangeRequest")


@_attrs_define
class PlanProjectBackupScheduleChangeRequest:
    """The requested schedule change and approved scope for a new review."""

    database: str
    """PostgreSQL database name or canonical UUID."""
    daily_at_utc: str
    """Exact proposed daily UTC start in HH:MM format."""
    minimum_headroom_seconds: int | Unset = UNSET
    environment_ids: list[UUID] | Unset = UNSET
    """Optional named-consent scope. The selected scope must include every protected consumer."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database = self.database

        daily_at_utc = self.daily_at_utc

        minimum_headroom_seconds = self.minimum_headroom_seconds

        environment_ids: list[str] | Unset = UNSET
        if not isinstance(self.environment_ids, Unset):
            environment_ids = []
            for environment_ids_item_data in self.environment_ids:
                environment_ids_item = str(environment_ids_item_data)
                environment_ids.append(environment_ids_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database": database,
                "daily_at_utc": daily_at_utc,
            }
        )
        if minimum_headroom_seconds is not UNSET:
            field_dict["minimum_headroom_seconds"] = minimum_headroom_seconds
        if environment_ids is not UNSET:
            field_dict["environment_ids"] = environment_ids

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database = d.pop("database")

        daily_at_utc = d.pop("daily_at_utc")

        minimum_headroom_seconds = d.pop("minimum_headroom_seconds", UNSET)

        _environment_ids = d.pop("environment_ids", UNSET)
        environment_ids: list[UUID] | Unset = UNSET
        if _environment_ids is not UNSET:
            environment_ids = []
            for environment_ids_item_data in _environment_ids:
                environment_ids_item = UUID(environment_ids_item_data)

                environment_ids.append(environment_ids_item)

        plan_project_backup_schedule_change_request = cls(
            database=database,
            daily_at_utc=daily_at_utc,
            minimum_headroom_seconds=minimum_headroom_seconds,
            environment_ids=environment_ids,
        )

        plan_project_backup_schedule_change_request.additional_properties = d
        return plan_project_backup_schedule_change_request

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
